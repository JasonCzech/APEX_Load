// Package scrub is the shared scrub-on-write component for captured traffic
// artifacts. Recorder sessions, runtime canary HAR exports, and any other
// HAR-with-bodies artifact pass through it before persistence so credentials,
// session tokens, and configured PII patterns never reach disk. Unlike
// design-time parameterization (pkg/convert/paramize), which replaces secrets
// with runnable templates, scrubbing is irreversible redaction.
package scrub

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/credential"
)

// Redacted replaces every scrubbed value.
const Redacted = credential.Redacted

// Rule is one custom pattern → replacement rewrite applied to values, bodies,
// and HAR content.
type Rule struct {
	Pattern     string `json:"pattern"`
	Replacement string `json:"replacement,omitempty"`
}

// Policy configures scrubbing. The zero value applies the built-in protections
// (auth headers, cookies, token-bearing query/body fields).
type Policy struct {
	// ExtraHeaders extends the built-in sensitive header set.
	ExtraHeaders []string `json:"extra_headers,omitempty"`
	// ExtraPatterns are customer-defined PII/sensitive-value rules.
	ExtraPatterns []Rule `json:"extra_patterns,omitempty"`
	// KeepCookies disables cookie redaction (cookies are scrubbed by default).
	KeepCookies bool `json:"keep_cookies,omitempty"`
}

// sensitiveParamPattern redacts token-bearing query string and form fields.
var sensitiveParamPattern = regexp.MustCompile(`(?i)((?:^|[&?;\s])(?:password|passwd|secret|token|access_token|refresh_token|id_token|api_key|apikey|session|session_id|sessionid|auth|csrf|xsrf|client_secret|private_key)=)([^&\s;#"']+)`)

// jsonFallbackFieldPattern redacts token-bearing JSON body fields. Correlation-time
// replay reconstruction runs against the raw server-side recording sidecar and
// the raw import content (not this scrubbed view), so session/CSRF tokens — live
// credentials that were previously left un-redacted here for correlation — are
// now redacted like any other secret. The structural redactor
// (redactSensitiveJSON) handles valid JSON; this generic regex is the fallback
// for JSON-ish bodies that do not parse strictly. Its field names are classified
// with credential.SensitiveName instead of maintaining a second vocabulary.
// unquoteJSONFieldName decodes a field name captured by the JSON field
// patterns, whose name group sits inside the source's own quotes. Decoding
// that quoted span from the source, rather than wrapping the captured bytes in
// new quotes, keeps the result identical without building a quoted string.
func unquoteJSONFieldName(value string, start, end int) (string, error) {
	if start < 1 || end >= len(value) || value[start-1] != '"' || value[end] != '"' {
		return "", strconv.ErrSyntax
	}
	return strconv.Unquote(value[start-1 : end+1])
}

var (
	jsonFallbackFieldPattern = regexp.MustCompile(`(?is)("((?:\\.|[^"\\])*)"\s*:\s*)("(?:\\.|[^"\\])*"|-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?|true|false|null)(\s*(?:[,}\]]|$))`)
	jsonStringFieldStart     = regexp.MustCompile(`(?is)("((?:\\.|[^"\\])*)"\s*:\s*")`)
	jsonAnyFieldStart        = regexp.MustCompile(`(?is)("((?:\\.|[^"\\])*)"\s*:\s*)`)
	jsonFieldAtStart         = regexp.MustCompile(`(?is)^\s*"(?:\\.|[^"\\])*"\s*:`)
	jsonFallbackScalar       = regexp.MustCompile(`^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$`)
	encodedParamPattern      = regexp.MustCompile(`(?i)(^|[&?;\s])([A-Za-z0-9_.%+\[\]-]+)=([^&\s;#"']+)`)
	xmlNamespaceDoubleAttr   = regexp.MustCompile(`(?is)(^|[[:space:]])(xmlns(?::[^\s=]+)?\s*=\s*")([^"]*)(")`)
	xmlNamespaceSingleAttr   = regexp.MustCompile(`(?is)(^|[[:space:]])(xmlns(?::[^\s=]+)?\s*=\s*')([^']*)(')`)
	multipartNameFallback    = regexp.MustCompile(`(?is)(?:^|;)\s*name\s*=\s*(?:"([^"\r\n;]*)|'([^'\r\n;]*)|([^;\s\r\n]+))`)
	namedSecretText          = regexp.MustCompile(`(?i)\b((?:jms[_-]?)?settlement[_-]?token|lock[_-]?token|receipt[_-]?handle|delivery[_-]?tag|session[_-]?token|csrf[_-]?token|xsrf[_-]?token)(\s*(?:=|:)\s*|\s+)(["']?)([^\s,;}\]"']+)(["']?)`)
	// opaqueDSNCredential covers driver DSNs whose credentials are not in URL
	// userinfo, so neither embeddedURLPattern nor the name=value matchers see
	// them. The Oracle thin form "jdbc:oracle:thin:user/password@//host:port/sid"
	// is the common one; JMeter JDBC samplers and connection-failure messages
	// carry it verbatim. Anchoring on the jdbc: scheme keeps ordinary text such
	// as "a/b@c.example" untouched.
	opaqueDSNCredential = regexp.MustCompile(`(?i)(\bjdbc:[a-z0-9+.-]+:(?:[a-z0-9+.-]+:)*[^\s/"'@]+/)([^\s/"'@]+)(@)`)
	jwtPattern          = regexp.MustCompile(`\b[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	highEntropyToken    = regexp.MustCompile(`\b[A-Za-z0-9+/=_-]{24,}\b`)
	// canonicalUUID is the RFC 4122 8-4-4-4-12 layout, any version. It exempts
	// identifiers from the bare-token entropy heuristic only; see redactBareTokens.
	canonicalUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	// embeddedURLPattern lets Value redact URL/DSN userinfo inside error and log
	// prose, not only when the whole input is a URL. Quotes and whitespace are
	// excluded so common net/http errors retain their surrounding syntax.
	embeddedURLPattern     = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]{1,15}://[^\s<>"']+`)
	embeddedEscapedHTTPURL = regexp.MustCompile(`(?i)\bhttps?:(?:\\/){2}[^\s<>"']+`)
)

const maxNestedURLSanitizeDepth = 4

// compiledRule is one ExtraPatterns rule with its regexp compiled exactly once.
type compiledRule struct {
	pattern     *regexp.Regexp
	replacement string
}

// compiledPolicy holds a policy together with its ExtraPatterns rules compiled
// up front, so per-value scrubbing reuses the same *regexp.Regexp instead of
// recompiling on every call. It is built once at the top of an entry point
// (Headers/HAR) and threaded through every per-value scrub for that artifact.
type compiledPolicy struct {
	policy Policy
	rules  []compiledRule
	// names classifies credential field, parameter and query names; nil is
	// SensitiveName. LegacyValue and LegacyValueURL set LegacySensitiveName.
	names func(string) bool
}

// sensitiveName classifies a credential name under the compiled policy's rule.
func (cp compiledPolicy) sensitiveName(name string) bool {
	if cp.names != nil {
		return cp.names(name)
	}
	return SensitiveName(name)
}

// sensitiveXMLName is SensitiveXMLName with the local name classified by the
// compiled policy's rule.
func (cp compiledPolicy) sensitiveXMLName(name string) bool {
	if cp.names == nil {
		return SensitiveXMLName(name)
	}
	if credential.SensitiveXMLName(name) {
		return true
	}
	local := name
	if separator := strings.LastIndexByte(local, ':'); separator >= 0 {
		local = local[separator+1:]
	}
	return cp.names(local)
}

// Compile compiles the policy's ExtraPatterns once, returning the invalid
// patterns so callers can surface them instead of silently redacting nothing.
// A nil/empty error slice means every custom pattern compiled cleanly. This is
// additive: existing callers that ignore custom-pattern validity keep working,
// while operators who want feedback on a typo'd PII rule can call it directly.
func (p Policy) Compile() (valid []*regexp.Regexp, errs []error) {
	cp, errs := p.compile()
	for _, rule := range cp.rules {
		valid = append(valid, rule.pattern)
	}
	return valid, errs
}

// compile builds a compiledPolicy, compiling each ExtraPatterns rule exactly
// once and collecting any invalid-pattern errors so they can be surfaced once
// at compile time rather than swallowed on every per-value call.
func (p Policy) compile() (compiledPolicy, []error) {
	cp := compiledPolicy{policy: p}
	var errs []error
	for _, rule := range p.ExtraPatterns {
		re, err := regexp.Compile(rule.Pattern)
		if err != nil {
			errs = append(errs, fmt.Errorf("scrub: invalid extra pattern %q: %w", rule.Pattern, err))
			continue
		}
		replacement := rule.Replacement
		if replacement == "" {
			replacement = Redacted
		}
		cp.rules = append(cp.rules, compiledRule{pattern: re, replacement: replacement})
	}
	return cp, errs
}

// SensitiveHeader reports whether a header is always scrubbed under the policy.
func (p Policy) SensitiveHeader(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if credential.AlwaysSensitiveHeader(name) {
		return true
	}
	if credential.CookieHeader(lower) {
		return !p.KeepCookies
	}
	if SensitiveName(name) {
		return true
	}
	for _, extra := range p.ExtraHeaders {
		if strings.EqualFold(strings.TrimSpace(extra), lower) {
			return true
		}
	}
	return false
}

// LegacySensitiveHeader is SensitiveHeader under the zero Policy as it was
// before qualified API-key names: credential.LegacyAlwaysSensitiveHeader, the
// cookie headers and LegacySensitiveName. It is frozen for stored runtime rows,
// as LegacySensitiveName is.
func LegacySensitiveHeader(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if credential.LegacyAlwaysSensitiveHeader(name) || credential.CookieHeader(lower) {
		return true
	}
	return LegacySensitiveName(name)
}

// Headers returns a copy of the map with sensitive headers redacted.
func Headers(headers map[string]string, policy Policy) map[string]string {
	if len(headers) == 0 {
		return headers
	}
	cp, _ := policy.compile()
	out := make(map[string]string, len(headers))
	for key, value := range headers {
		if policy.SensitiveHeader(key) {
			out[key] = Redacted
			continue
		}
		out[key] = cp.value(value)
	}
	return out
}

// Value applies the built-in body/query token patterns and the policy's custom
// rules to a string. ExtraPatterns are compiled per call; for hot paths that
// scrub many values under one policy (Headers, HAR), the policy is compiled
// once and reused. Invalid custom patterns are surfaced via Policy.Compile.
func Value(value string, policy Policy) string {
	if value == "" {
		return value
	}
	cp, _ := policy.compile()
	return cp.value(value)
}

// ValueLabel scrubs a stable, operator-facing identity label without applying
// the blanket JWT/high-entropy token heuristic. Labels still receive all
// structured credential detection and explicit policy rules. Callers that also
// govern exact runtime values must apply those matchers before and after this
// function.
func ValueLabel(value string, policy Policy) string {
	if value == "" {
		return value
	}
	cp, _ := policy.compile()
	return cp.valueLabel(value)
}

// ValueURL scrubs a URL string: sensitive query parameters and custom rules are
// applied, but the blanket JWT/high-entropy heuristics are skipped because they
// corrupt hostnames and content-hashed paths (see compiledPolicy.valueURL).
func ValueURL(value string, policy Policy) string {
	if value == "" {
		return value
	}
	cp, _ := policy.compile()
	return cp.valueURL(value)
}

// ValueURLWithNames is ValueURL under the zero Policy with query and fragment
// names (nested URLs included) classified by names instead of SensitiveName.
func ValueURLWithNames(value string, names func(string) bool) string {
	if value == "" {
		return value
	}
	return compiledPolicy{names: names}.valueURL(value)
}

// LegacyValueURL is ValueURL under the zero Policy with query and fragment
// names classified by LegacySensitiveName. Like that rule it is frozen: pkg/api
// classifies and hashes stored runtime rows by it, so a URL a stored row kept
// is never re-masked or repaired under a wider rule it was not written under.
func LegacyValueURL(value string) string {
	if value == "" {
		return value
	}
	return compiledPolicy{names: LegacySensitiveName}.valueURL(value)
}

// LegacyValue is Value under the zero Policy with field, parameter and query
// names classified by LegacySensitiveName, frozen as LegacyValueURL is.
func LegacyValue(value string) string {
	if value == "" {
		return value
	}
	return compiledPolicy{names: LegacySensitiveName}.value(value)
}

// value applies the built-in body/query token patterns and the policy's
// pre-compiled custom rules to a string, reusing the compiled regexps.
func (cp compiledPolicy) value(value string) string {
	return cp.valueWithBareTokenHeuristics(value, true)
}

// applyRules applies only the policy's custom rules to a value.
func (cp compiledPolicy) applyRules(value string) string {
	for _, rule := range cp.rules {
		value = rule.pattern.ReplaceAllString(value, rule.replacement)
	}
	return value
}

func (cp compiledPolicy) valueLabel(value string) string {
	return cp.valueWithBareTokenHeuristics(value, false)
}

func (cp compiledPolicy) valueWithBareTokenHeuristics(value string, redactBare bool) string {
	if value == "" {
		return value
	}
	value, restoreURLs := cp.protectEmbeddedURLs(value)
	redactedJSON, jsonChanged, validJSON := redactSensitiveJSONNamed(value, cp.sensitiveName)
	if jsonChanged {
		value = redactedJSON
	}
	if !validJSON {
		value = redactJSONFallbackFields(value, cp.sensitiveName)
	}
	// Scrub XML before generic name=value patterns. Invalid unquoted XML
	// attributes otherwise let the generic matcher consume structural `/>`
	// bytes along with the value. The marker guards below keep the already
	// classified XML span and its surrounding syntax intact.
	value = redactXMLFields(value, cp.sensitiveXMLName)
	value = sensitiveParamPattern.ReplaceAllStringFunc(value, func(parameter string) string {
		matches := sensitiveParamPattern.FindStringSubmatch(parameter)
		if len(matches) != 3 || strings.HasPrefix(matches[2], Redacted) {
			return parameter
		}
		return matches[1] + Redacted
	})
	value = encodedParamPattern.ReplaceAllStringFunc(value, func(parameter string) string {
		matches := encodedParamPattern.FindStringSubmatch(parameter)
		if len(matches) != 4 || !cp.sensitiveName(matches[2]) ||
			strings.HasPrefix(matches[3], Redacted) {
			return parameter
		}
		return matches[1] + matches[2] + "=" + Redacted
	})
	value = redactMultipartFields(value, cp.sensitiveName)
	value = opaqueDSNCredential.ReplaceAllString(value, "${1}"+Redacted+"${3}")
	value = namedSecretText.ReplaceAllString(value, "${1}${2}${3}"+Redacted+"${5}")
	if redactBare {
		value = redactBareTokens(value)
	}
	value = restoreURLs(value)
	// Run custom rules against the restored whole value. A rule may deliberately
	// include context immediately before an URL (for example
	// `callback=https://...`), which cannot match while the URL is represented by
	// an internal placeholder. valueURL already applies the same rules inside the
	// URL span, matching the historical two-pass behavior.
	for _, rule := range cp.rules {
		value = rule.pattern.ReplaceAllString(value, rule.replacement)
	}
	return value
}

// protectEmbeddedURLs keeps safe URL structure out of the generic bare-token
// pass. URL credentials and sensitive query/fragment values are scrubbed before
// protection; the placeholders are JSON/XML/text-safe and selected so they
// cannot collide with the input.
func (cp compiledPolicy) protectEmbeddedURLs(value string) (string, func(string) string) {
	if !embeddedURLPattern.MatchString(value) &&
		!embeddedEscapedHTTPURL.MatchString(value) &&
		!xmlNamespaceDoubleAttr.MatchString(value) &&
		!xmlNamespaceSingleAttr.MatchString(value) {
		return value, func(result string) string { return result }
	}

	// A digest-derived, separator-grouped prefix is effectively collision-free
	// for this input without the repeated full-string scans of the old
	// grow-until-unique loop. The short hyphen-separated groups also keep the
	// internal marker out of the generic high-entropy-token detector.
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
	var prefixBuilder strings.Builder
	prefixBuilder.WriteString("APEXURL~")
	for offset := 0; offset < len(digest); offset += 4 {
		prefixBuilder.WriteString(digest[offset : offset+4])
		prefixBuilder.WriteByte('~')
	}
	prefix := prefixBuilder.String()
	for strings.Contains(value, prefix) {
		// The digest makes a collision vanishingly unlikely, while this bounded
		// grow-until-absent check makes the placeholder contract deterministic:
		// no literal input span can ever be mistaken for an internal marker.
		prefix += "~"
	}
	var protected []string
	protectValue := func(candidate string) string {
		placeholder := prefix + strconv.Itoa(len(protected)) + "Z"
		protected = append(protected, candidate)
		return placeholder
	}
	protectNamespaceValues := func(input string, pattern *regexp.Regexp) string {
		return pattern.ReplaceAllStringFunc(input, func(attribute string) string {
			match := pattern.FindStringSubmatchIndex(attribute)
			if len(match) < 10 {
				return attribute
			}
			uriStart, uriEnd := match[6], match[7]
			sanitized := cp.valueURL(attribute[uriStart:uriEnd])
			return attribute[:uriStart] + protectValue(sanitized) + attribute[uriEnd:]
		})
	}
	// Namespace identifiers are URIs, but many valid forms (notably urn:...)
	// do not contain :// and therefore are not found by embeddedURLPattern.
	// Protect their values before generic URL replacement so the placeholders
	// never nest and every safe namespace value survives the bare-token pass.
	value = protectNamespaceValues(value, xmlNamespaceDoubleAttr)
	value = protectNamespaceValues(value, xmlNamespaceSingleAttr)
	value = embeddedEscapedHTTPURL.ReplaceAllStringFunc(value, func(candidate string) string {
		var decoded string
		err := json.Unmarshal([]byte(`"`+candidate+`"`), &decoded)
		if err != nil ||
			(!strings.HasPrefix(strings.ToLower(decoded), "http://") &&
				!strings.HasPrefix(strings.ToLower(decoded), "https://")) {
			return candidate
		}
		sanitized := cp.valueURL(decoded)
		if sanitized == decoded {
			return protectValue(candidate)
		}
		quoted := strconv.Quote(sanitized)
		escaped := quoted[1 : len(quoted)-1]
		if strings.Contains(candidate, `\/`) {
			escaped = strings.ReplaceAll(escaped, `/`, `\/`)
		}
		return protectValue(escaped)
	})
	value = embeddedURLPattern.ReplaceAllStringFunc(value, func(candidate string) string {
		sanitized := cp.valueURL(candidate)
		lower := strings.ToLower(candidate)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			// Non-HTTP schemes may carry opaque credentials in their path. Sanitize
			// their URL components, but leave the span visible to the generic
			// high-entropy/JWT pass instead of granting the HTTP(S) safe-path
			// exemption.
			return sanitized
		}
		return protectValue(sanitized)
	})
	restorePattern := regexp.MustCompile(regexp.QuoteMeta(prefix) + `[0-9]+Z`)
	return value, func(result string) string {
		return restorePattern.ReplaceAllStringFunc(result, func(placeholder string) string {
			indexText := strings.TrimSuffix(strings.TrimPrefix(placeholder, prefix), "Z")
			index, err := strconv.Atoi(indexText)
			if err != nil || index < 0 || index >= len(protected) {
				return placeholder
			}
			return protected[index]
		})
	}
}

// valueURL scrubs a URL: it redacts sensitive query parameters and applies
// custom rules, but deliberately skips the blanket JWT/high-entropy heuristics.
// Those match structurally on any three 8+-char dot-separated labels (every
// multi-label hostname) and on any 24+-char base64-ish run (content-hashed
// asset paths), so running them over a URL corrupts the host/path — replacing
// the request URL itself with [REDACTED] and breaking HAR re-import — without
// catching anything the query-param redaction does not already handle.
func (cp compiledPolicy) valueURL(value string) string {
	if value == "" {
		return value
	}
	out := redactURLBuiltIns(value, 0, cp.sensitiveName)
	for _, rule := range cp.rules {
		out = rule.pattern.ReplaceAllString(out, rule.replacement)
	}
	return out
}

func redactURLBuiltIns(value string, depth int, names func(string) bool) string {
	// Split scheme/host/path from the query and fragment by hand (NOT url.Parse +
	// String(), which would re-encode/normalize parts a token-redaction touched).
	// Query/fragment param VALUES are redacted individually so the param NAME is
	// never swallowed and percent-escapes are decoded before the credential-shape
	// check, while scheme/host/path — where multi-label hosts and content-hashed
	// asset filenames live — are left byte-for-byte intact.
	base, fragment, hasFragment := strings.Cut(value, "#")
	path, query, hasQuery := strings.Cut(base, "?")
	out := redactURLUserinfo(path)
	if hasQuery {
		out += "?" + redactURLParamsDepth(query, depth, names)
	}
	if hasFragment {
		out += "#" + redactURLParamsDepth(fragment, depth, names)
	}
	// Rescan every query-like assignment rather than relying only on the outer
	// key/value split. A malformed percent escape can corrupt a nested URL's
	// scheme prefix (h%ZZttps://...) while its own ?password= query remains
	// recognizable and must still fail closed.
	return redactSensitiveQueryAssignments(out, names)
}

// redactURLUserinfo removes credentials from the authority without parsing and
// re-serializing the rest of the URL (which would normalize evidence paths).
func redactURLUserinfo(path string) string {
	schemeEnd := strings.Index(path, "://")
	if schemeEnd < 0 {
		return path
	}
	authorityStart := schemeEnd + 3
	authorityEnd := len(path)
	if offset := strings.IndexAny(path[authorityStart:], "/\\"); offset >= 0 {
		authorityEnd = authorityStart + offset
	}
	authority := path[authorityStart:authorityEnd]
	at := strings.LastIndex(authority, "@")
	if at < 0 {
		return path
	}
	userinfo := authority[:at]
	replacement := Redacted
	if strings.Contains(userinfo, ":") {
		replacement += ":" + Redacted
	}
	return path[:authorityStart] + replacement + "@" + authority[at+1:] + path[authorityEnd:]
}

// redactURLParams redacts secret-shaped VALUES in a URL query or fragment segment
// (key=value pairs joined by '&'). The param name is preserved; only the value is
// replaced. Values under a recognized sensitive param name are always redacted;
// otherwise the DECODED value (percent-escapes resolved, so an encoded signature
// is still caught) is checked with the credential-shape heuristics. Bare segments
// with no '=' are treated as a single opaque token.
func redactURLParams(segment string) string {
	return redactURLParamsDepth(segment, 0, SensitiveName)
}

func redactURLParamsDepth(segment string, depth int, names func(string) bool) string {
	if segment == "" {
		return segment
	}
	var out strings.Builder
	out.Grow(len(segment))
	for len(segment) > 0 {
		separator := strings.IndexAny(segment, "&;")
		part := segment
		delimiter := ""
		if separator >= 0 {
			part = segment[:separator]
			delimiter = segment[separator : separator+1]
			segment = segment[separator+1:]
		} else {
			segment = ""
		}
		key, val, hasEq := strings.Cut(part, "=")
		if !hasEq {
			if urlTokenLooksSensitive(part) {
				part = Redacted
			}
		} else if names(key) {
			part = key + "=" + Redacted
		} else if nested, changed, nestedURL := sanitizeNestedHTTPURL(val, depth, names); changed {
			part = key + "=" + nested
		} else if nested, changed, nestedPath := sanitizeNestedRelativePath(val, depth, names); changed {
			part = key + "=" + nested
		} else if !nestedURL && !nestedPath && !PublicCacheKey(key, val) && urlTokenLooksSensitive(val) {
			part = key + "=" + Redacted
		}
		out.WriteString(part)
		out.WriteString(delimiter)
	}
	return out.String()
}

type rawDecodedByte struct {
	start int
	end   int
}

// sanitizeNestedHTTPURL sanitizes a query value that is itself an HTTP(S)
// URL. nestedURL reports that it is one, changed or not: its own values were
// then inspected one by one, as a top-level URL's are, so the caller does not
// judge it whole as well. Judged whole, its host and path read as one
// high-entropy token and hid the URL, with any project-secret reference
// bound inside it.
func sanitizeNestedHTTPURL(raw string, depth int, names func(string) bool) (sanitizedValue string, changed, nestedURL bool) {
	decoded, spans, ok := queryUnescapeWithSpans(raw)
	if !ok {
		// Once a query value has established an HTTP(S) prefix, a malformed
		// percent escape later in that value must not disable recursive
		// sanitization. We cannot safely determine which nested component the
		// malformed bytes belong to, so fail closed for the whole nested URL.
		if rawBeginsHTTPURL(raw) {
			return url.QueryEscape(Redacted), true, true
		}
		return raw, false, false
	}
	lower := strings.ToLower(decoded)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return raw, false, false
	}

	sanitized := Redacted
	if depth < maxNestedURLSanitizeDepth {
		sanitized = redactURLBuiltIns(decoded, depth+1, names)
	}
	if sanitized == decoded {
		return raw, false, true
	}
	rewritten, ok := rewriteDecodedURLPreservingEscapes(raw, decoded, sanitized, spans)
	if !ok {
		// The decoded value is already known to contain an HTTP(S) URL and the
		// sanitizer changed it. If alignment ever fails, fail closed instead of
		// returning the original nested credential.
		return url.QueryEscape(Redacted), true, true
	}
	return rewritten, true, true
}

// sanitizeNestedRelativePath treats a query value that is a site-relative
// path (Salesforce Lightning's ws=/lightning/r/Account/<id>/view) as a nested
// URL: its path is kept and its own query and fragment values are inspected,
// as a nested HTTP(S) URL's are. Judged whole, the path reads as one
// high-entropy token. nestedPath reports that the value is such a path.
//
// Only a path made entirely of recognizably non-secret segments qualifies
// (see siteRelativePath); anything else is judged whole as before.
func sanitizeNestedRelativePath(raw string, depth int, names func(string) bool) (sanitizedValue string, changed, nestedPath bool) {
	decoded, spans, ok := queryUnescapeWithSpans(raw)
	if !ok || !siteRelativePath(decoded) {
		return raw, false, false
	}
	sanitized := Redacted
	if depth < maxNestedURLSanitizeDepth {
		sanitized = redactURLBuiltIns(decoded, depth+1, names)
	}
	if sanitized == decoded {
		return raw, false, true
	}
	rewritten, ok := rewriteDecodedURLPreservingEscapes(raw, decoded, sanitized, spans)
	if !ok {
		return url.QueryEscape(Redacted), true, true
	}
	return rewritten, true, true
}

func siteRelativePath(value string) bool {
	path, _, _ := strings.Cut(value, "?")
	path, _, _ = strings.Cut(path, "#")
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return false
	}
	segments := strings.Split(strings.TrimSuffix(path[1:], "/"), "/")
	if len(segments) < 2 || !lowercaseWord(segments[0]) {
		return false
	}
	for _, segment := range segments {
		if !safePathSegment(segment) {
			return false
		}
	}
	return true
}

// safePathSegment reports whether a path segment is recognizably not a
// secret: a word or API name without digits (r, view, Interaction__c,
// BuyFlow), a short lowercase name with digits (v58), a Salesforce
// 18-character record id whose checksum holds, or a bound {{...}} reference
// or the script projection's placeholder for one. Random tokens, even short
// ones, are none of these.
func safePathSegment(segment string) bool {
	switch {
	case segment == "":
		return false
	case wordSegment.MatchString(segment):
		return true
	case len(segment) <= 8 && lowercaseWord(segment):
		return true
	case salesforceRecordID(segment):
		return true
	case boundReferenceSegment.MatchString(segment), projectionPlaceholderSegment.MatchString(segment):
		return true
	default:
		return false
	}
}

var (
	wordSegment = regexp.MustCompile(`^[A-Za-z][A-Za-z_-]*$`)
	// boundReferenceSegment is one {{...}} template reference.
	boundReferenceSegment = regexp.MustCompile(`^\{\{[A-Za-z0-9_.()\-]+\}\}$`)
	// projectionPlaceholderSegment mirrors the placeholders the script
	// projections swap a bound reference for before scrubbing:
	// importreview.ScriptProjectionPlaceholderPrefix + index + "Z", and
	// scriptdisclosure's uniquePlaceholder forms (apex~binding~<n>~safe and
	// the template prefix apex~template~0~safe~ + index + "~safe").
	projectionPlaceholderSegment = regexp.MustCompile(`^(?:apex[a-z]+(?:~[0-9a-f]{4}){16}~+[0-9]+Z|apex~[a-z]+~[0-9]+~safe(?:~+[0-9]+~safe)?~*)$`)
)

// salesforceRecordID reports whether value is an 18-character Salesforce id:
// 15 alphanumerics and a 3-character suffix that encodes which of them are
// upper case. A random 18-character string passes with odds of 1 in 32,768.
func salesforceRecordID(value string) bool {
	if len(value) != 18 {
		return false
	}
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ012345"
	for chunk := 0; chunk < 3; chunk++ {
		flags := 0
		for offset := 0; offset < 5; offset++ {
			ch := value[chunk*5+offset]
			switch {
			case ch >= 'A' && ch <= 'Z':
				flags |= 1 << offset
			case ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9':
			default:
				return false
			}
		}
		if value[15+chunk] != alphabet[flags] {
			return false
		}
	}
	return true
}

func lowercaseWord(value string) bool {
	if value == "" || value[0] < 'a' || value[0] > 'z' {
		return false
	}
	for index := 0; index < len(value); index++ {
		ch := value[index]
		if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') && ch != '-' && ch != '_' {
			return false
		}
	}
	return true
}

// rawBeginsHTTPURL recognizes a literal, encoded, or mixed-encoded HTTP(S)
// scheme without decoding beyond the prefix. This lets callers establish that
// an otherwise malformed query value is a nested URL while avoiding any claim
// that the remainder was decoded successfully.
func rawBeginsHTTPURL(raw string) bool {
	const longestScheme = len("https://")
	decoded := make([]byte, 0, longestScheme)
	for index := 0; index < len(raw) && len(decoded) < longestScheme; {
		switch raw[index] {
		case '%':
			if index+2 >= len(raw) {
				return false
			}
			high, highOK := fromHex(raw[index+1])
			low, lowOK := fromHex(raw[index+2])
			if !highOK || !lowOK {
				return false
			}
			decoded = append(decoded, high<<4|low)
			index += 3
		case '+':
			decoded = append(decoded, ' ')
			index++
		default:
			decoded = append(decoded, raw[index])
			index++
		}

		prefix := strings.ToLower(string(decoded))
		if prefix == "http://" || prefix == "https://" {
			return true
		}
		if !strings.HasPrefix("http://", prefix) && !strings.HasPrefix("https://", prefix) {
			return false
		}
	}
	return false
}

// redactSensitiveQueryAssignments finds sensitive name=value pairs at every
// query-like delimiter, including pairs nested inside a nonsensitive outer
// value. It intentionally does not skip an outer value as one opaque match, so
// a malformed nested URL cannot hide a later ?password= assignment.
func redactSensitiveQueryAssignments(value string, sensitiveName func(string) bool) string {
	if value == "" || sensitiveName == nil || !strings.Contains(value, "=") {
		return value
	}
	spans := make([]redactionSpan, 0, 1)
	for index := 0; index < len(value); index++ {
		if index > 0 && !isQueryAssignmentDelimiter(value[index-1]) {
			continue
		}
		keyStart := index
		for index < len(value) && isQueryAssignmentKeyByte(value[index]) {
			index++
		}
		if index == keyStart || index >= len(value) || value[index] != '=' {
			continue
		}
		rawKey := value[keyStart:index]
		key := rawKey
		if decoded, err := url.QueryUnescape(rawKey); err == nil {
			key = decoded
		}
		if !sensitiveName(key) {
			continue
		}
		valueStart := index + 1
		if valueStart >= len(value) || isQueryValueDelimiter(value[valueStart]) {
			continue
		}
		valueEnd := valueStart
		for valueEnd < len(value) && !isQueryValueDelimiter(value[valueEnd]) {
			valueEnd++
		}
		// When this generic nested-query pass follows XML redaction, an invalid
		// unquoted attribute can look like password=[REDACTED]/>. The trailing
		// slash is known to be the XML self-close delimiter only when the complete
		// preceding value was already scrubbed. Never infer that role from an
		// arbitrary credential suffix: for password=/>, the slash is the complete
		// credential value and must be redacted.
		if valueEnd > valueStart && valueEnd < len(value) &&
			value[valueEnd] == '>' && value[valueEnd-1] == '/' &&
			value[valueStart:valueEnd-1] == Redacted {
			continue
		}
		if value[valueStart:valueEnd] == Redacted {
			continue
		}
		spans = append(spans, redactionSpan{start: valueStart, end: valueEnd})
	}
	return applyRedactionSpans(value, spans)
}

func isQueryAssignmentDelimiter(ch byte) bool {
	switch ch {
	case '?', '#', '&', ';', ' ', '\t', '\r', '\n':
		return true
	default:
		return false
	}
}

func isQueryAssignmentKeyByte(ch byte) bool {
	return (ch >= 'A' && ch <= 'Z') ||
		(ch >= 'a' && ch <= 'z') ||
		(ch >= '0' && ch <= '9') ||
		ch == '_' || ch == '-' || ch == '.' || ch == '%' ||
		ch == '+' || ch == '[' || ch == ']'
}

func isQueryValueDelimiter(ch byte) bool {
	switch ch {
	case '?', '#', '&', ';', ' ', '\t', '\r', '\n', '"', '\'', '<', '>':
		return true
	default:
		return false
	}
}

func queryUnescapeWithSpans(raw string) (string, []rawDecodedByte, bool) {
	var decoded strings.Builder
	decoded.Grow(len(raw))
	spans := make([]rawDecodedByte, 0, len(raw))
	for index := 0; index < len(raw); {
		start := index
		switch raw[index] {
		case '%':
			if index+2 >= len(raw) {
				return "", nil, false
			}
			high, highOK := fromHex(raw[index+1])
			low, lowOK := fromHex(raw[index+2])
			if !highOK || !lowOK {
				return "", nil, false
			}
			decoded.WriteByte(high<<4 | low)
			index += 3
		case '+':
			decoded.WriteByte(' ')
			index++
		default:
			decoded.WriteByte(raw[index])
			index++
		}
		spans = append(spans, rawDecodedByte{start: start, end: index})
	}
	return decoded.String(), spans, true
}

func fromHex(value byte) (byte, bool) {
	switch {
	case value >= '0' && value <= '9':
		return value - '0', true
	case value >= 'a' && value <= 'f':
		return value - 'a' + 10, true
	case value >= 'A' && value <= 'F':
		return value - 'A' + 10, true
	default:
		return 0, false
	}
}

func rewriteDecodedURLPreservingEscapes(
	raw, decoded, sanitized string,
	spans []rawDecodedByte,
) (string, bool) {
	if len(spans) != len(decoded) {
		return "", false
	}
	segments, redactions := splitSanitizedURLRedactions(sanitized)
	if len(redactions) == 0 || !strings.HasPrefix(decoded, segments[0]) {
		return "", false
	}

	rawRange := func(start, end int) string {
		if start >= end {
			return ""
		}
		return raw[spans[start].start:spans[end-1].end]
	}
	var out strings.Builder
	out.Grow(len(raw) + len(redactions)*len(Redacted))
	decodedAt := len(segments[0])
	out.WriteString(rawRange(0, decodedAt))
	for index, redaction := range redactions {
		next := segments[index+1]
		if strings.HasPrefix(decoded[decodedAt:], redaction) {
			// An already-redacted source token is unchanged context, not a new
			// edit. Preserve its original percent-escape spelling byte-for-byte.
			out.WriteString(rawRange(decodedAt, decodedAt+len(redaction)))
			decodedAt += len(redaction)
			if !strings.HasPrefix(decoded[decodedAt:], next) {
				return "", false
			}
			out.WriteString(rawRange(decodedAt, decodedAt+len(next)))
			decodedAt += len(next)
			continue
		}
		nextAt := decodedAt
		if next == "" {
			if index == len(redactions)-1 {
				nextAt = len(decoded)
			}
		} else {
			// Prefer the last viable anchor. Choosing an earlier copy that
			// happens to occur inside the removed credential could retain the
			// tail of that credential; consuming more is the fail-closed choice.
			offset := strings.LastIndex(decoded[decodedAt:], next)
			if offset < 0 {
				return "", false
			}
			nextAt = decodedAt + offset
		}
		out.WriteString(queryEscapeRedaction(redaction))
		out.WriteString(rawRange(nextAt, nextAt+len(next)))
		decodedAt = nextAt + len(next)
	}
	if decodedAt != len(decoded) {
		return "", false
	}
	return out.String(), true
}

// queryEscapeRedaction escapes a redaction for a query value only where the
// value's structure needs it, so a literal [REDACTED] stays literal inside a
// nested URL as it does in a top-level parameter, where credential review
// finds it, and an already-escaped placeholder keeps decoding to itself.
func queryEscapeRedaction(redaction string) string {
	var out strings.Builder
	for index := 0; index < len(redaction); index++ {
		c := redaction[index]
		if c <= ' ' || c >= 0x7f || strings.IndexByte("%&+=#;", c) >= 0 {
			fmt.Fprintf(&out, "%%%02X", c)
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

// nestedQueryDelimiterPattern matches a literal or percent-encoded (at any
// depth) URL delimiter: ? & # ; or =.
var nestedQueryDelimiterPattern = regexp.MustCompile(`(?i)[?&#;=]|%(?:25)*(?:3F|26|23|3B|3D)`)

// ProtectNestedQueryPairs hides from ValueURL each name=value pair inside a
// percent-encoded nested URL whose value is exactly one of the spans of text
// in values (start-ordered [start, end) pairs). The pair's '=' is written %3D
// (%253D a level deeper) and its name follows a ? & # or ; escaped to the same
// depth, so the name is a nested parameter's, never part of a value. ValueURL
// redacts a nested value under a sensitive name whatever it holds, so a
// caller keeping a reference it bound there replaces the pair first: each
// becomes placeholder(n), which must itself pass through ValueURL unchanged,
// and the pairs come back keyed by placeholder for restoring.
func ProtectNestedQueryPairs(text string, values [][]int, placeholder func(int) string) (string, map[string]string) {
	var out strings.Builder
	var pairs map[string]string
	var delimiters [][]int
	cursor := 0
	for _, span := range values {
		start, end := span[0], span[1]
		if start < cursor {
			continue
		}
		equals := percentEscapeStart(text[cursor:start], "3D")
		if equals < 0 {
			continue
		}
		equals += cursor
		if !nestedQueryValueEnds(text[end:], start-equals) {
			continue
		}
		if delimiters == nil {
			delimiters = nestedQueryDelimiterPattern.FindAllStringIndex(text, -1)
		}
		// The name runs back to the nearest delimiter, which must open a
		// nested pair at the '=' sign's depth.
		previous := sort.Search(len(delimiters), func(index int) bool { return delimiters[index][1] > equals }) - 1
		if previous < 0 || delimiters[previous][0] < cursor || delimiters[previous][1] == equals {
			continue
		}
		delimiter := text[delimiters[previous][0]:delimiters[previous][1]]
		switch strings.ToUpper(delimiter[max(0, len(delimiter)-2):]) {
		case "3F", "26", "23", "3B":
		default:
			continue
		}
		if delimiter[0] != '%' || len(delimiter) != start-equals {
			continue
		}
		nameStart := delimiters[previous][1]
		if pairs == nil {
			pairs = make(map[string]string)
		}
		key := placeholder(len(pairs))
		pairs[key] = text[nameStart:end]
		out.WriteString(text[cursor:nameStart])
		out.WriteString(key)
		cursor = end
	}
	if pairs == nil {
		return text, nil
	}
	out.WriteString(text[cursor:])
	return out.String(), pairs
}

// percentEscapeStart returns where text ends with the percent escape of hex,
// itself escaped any number of times (%3D, %253D, ...), or -1.
func percentEscapeStart(text, hex string) int {
	at := len(text) - len(hex)
	if at < 1 || !strings.EqualFold(text[at:], hex) {
		return -1
	}
	for {
		if text[at-1] == '%' {
			return at - 1
		}
		if at < 3 || text[at-2:at] != "25" {
			return -1
		}
		at -= 2
	}
}

// nestedQueryValueEnds reports whether a nested query value whose '=' was
// an escape escapeLength bytes long ends at the start of rest: at its end, or
// at a literal & # or ;, or one escaped no deeper than that '=' (a deeper one
// is a character of the value).
func nestedQueryValueEnds(rest string, escapeLength int) bool {
	if rest == "" || strings.IndexByte("&#;", rest[0]) >= 0 {
		return true
	}
	if rest[0] != '%' {
		return false
	}
	at := 1
	for len(rest) >= at+4 && rest[at:at+2] == "25" {
		at += 2
	}
	if len(rest) < at+2 || at+2 > escapeLength {
		return false
	}
	switch strings.ToUpper(rest[at : at+2]) {
	case "26", "23", "3B":
		return true
	}
	return false
}

func splitSanitizedURLRedactions(value string) ([]string, []string) {
	variants := make([]string, 0, maxNestedURLSanitizeDepth+2)
	variant := Redacted
	for depth := 0; depth <= maxNestedURLSanitizeDepth+1; depth++ {
		variants = append(variants, variant)
		variant = url.QueryEscape(variant)
	}

	segments := make([]string, 0, 2)
	redactions := make([]string, 0, 1)
	cursor := 0
	for cursor < len(value) {
		nextAt := -1
		nextToken := ""
		for _, candidate := range variants {
			if offset := strings.Index(value[cursor:], candidate); offset >= 0 &&
				(nextAt < 0 || offset < nextAt ||
					(offset == nextAt && len(candidate) > len(nextToken))) {
				nextAt = offset
				nextToken = candidate
			}
		}
		if nextAt < 0 {
			break
		}
		absolute := cursor + nextAt
		segments = append(segments, value[cursor:absolute])
		redactions = append(redactions, nextToken)
		cursor = absolute + len(nextToken)
	}
	if len(redactions) == 0 {
		return nil, nil
	}
	segments = append(segments, value[cursor:])
	return segments, redactions
}

// redactMultipartFields redacts complete part bodies using the exact boundary
// declared by the first multipart delimiter line. A credential part may
// contain arbitrary CRLF-- text; only CRLF--<that-boundary> terminates it.
func redactMultipartFields(body string, sensitiveName func(string) bool) string {
	if body == "" || sensitiveName == nil {
		return body
	}
	boundary, boundaryAt, ok := inferMultipartBoundary(body)
	if !ok {
		return body
	}

	spans := make([]redactionSpan, 0, 1)
	for boundaryAt >= 0 {
		partStart, closing, valid := multipartBoundaryLineEnd(body, boundaryAt, boundary)
		if !valid || closing || partStart >= len(body) {
			break
		}
		nextBoundary := findMultipartBoundary(body, boundary, partStart)
		partEnd := len(body)
		if nextBoundary >= 0 {
			partEnd = nextBoundary
		}

		headerEnd, valueStart, hasHeaderBoundary := multipartHeaderBoundary(body, partStart, partEnd)
		headerBlock := body[partStart:partEnd]
		if hasHeaderBoundary {
			headerBlock = body[partStart:headerEnd]
		}
		sensitive := multipartFieldSensitive(headerBlock, sensitiveName)
		if sensitive {
			if !hasHeaderBoundary {
				valueStart = multipartHeaderLineEnd(body, partStart, partEnd)
			}
			valueEnd := partEnd
			if nextBoundary >= 0 {
				valueEnd = trimMultipartBoundaryNewline(body, valueStart, valueEnd)
			}
			if valueStart <= valueEnd {
				spans = append(spans, redactionSpan{start: valueStart, end: valueEnd})
			}
		}

		if nextBoundary < 0 {
			break
		}
		boundaryAt = nextBoundary
	}
	return applyRedactionSpans(body, spans)
}

func inferMultipartBoundary(body string) (string, int, bool) {
	lineStart := 0
	for lineStart < len(body) {
		lineEnd := strings.IndexByte(body[lineStart:], '\n')
		if lineEnd < 0 {
			lineEnd = len(body)
		} else {
			lineEnd += lineStart
		}
		line := strings.TrimSuffix(body[lineStart:lineEnd], "\r")
		if strings.HasPrefix(line, "--") {
			boundary := strings.TrimSuffix(line[2:], "--")
			if boundary != "" && len(boundary) <= 200 &&
				!strings.ContainsAny(boundary, "\r\n") {
				if _, _, ok := multipartBoundaryLineEnd(body, lineStart, boundary); ok {
					return boundary, lineStart, true
				}
			}
		}
		if lineEnd >= len(body) {
			break
		}
		lineStart = lineEnd + 1
	}
	return "", 0, false
}

func findMultipartBoundary(body, boundary string, start int) int {
	marker := "--" + boundary
	searchAt := start
	for searchAt < len(body) {
		relative := strings.Index(body[searchAt:], marker)
		if relative < 0 {
			return -1
		}
		candidate := searchAt + relative
		atLineStart := candidate == 0 || body[candidate-1] == '\n'
		if atLineStart {
			if _, _, ok := multipartBoundaryLineEnd(body, candidate, boundary); ok {
				return candidate
			}
		}
		searchAt = candidate + len(marker)
	}
	return -1
}

func multipartBoundaryLineEnd(body string, start int, boundary string) (int, bool, bool) {
	marker := "--" + boundary
	if start < 0 || start+len(marker) > len(body) ||
		body[start:start+len(marker)] != marker ||
		(start > 0 && body[start-1] != '\n') {
		return 0, false, false
	}
	cursor := start + len(marker)
	closing := false
	if strings.HasPrefix(body[cursor:], "--") {
		closing = true
		cursor += 2
	}
	for cursor < len(body) && (body[cursor] == ' ' || body[cursor] == '\t') {
		cursor++
	}
	switch {
	case cursor == len(body):
		return cursor, closing, true
	case body[cursor] == '\n':
		return cursor + 1, closing, true
	case body[cursor] == '\r' && cursor+1 < len(body) && body[cursor+1] == '\n':
		return cursor + 2, closing, true
	default:
		return 0, false, false
	}
}

func multipartHeaderBoundary(body string, start, end int) (int, int, bool) {
	if start < 0 || end < start || end > len(body) {
		return 0, 0, false
	}
	part := body[start:end]
	bestAt := -1
	separatorLength := 0
	for _, separator := range []string{"\r\n\r\n", "\n\n"} {
		if relative := strings.Index(part, separator); relative >= 0 &&
			(bestAt < 0 || relative < bestAt) {
			bestAt = relative
			separatorLength = len(separator)
		}
	}
	if bestAt < 0 {
		return 0, 0, false
	}
	return start + bestAt, start + bestAt + separatorLength, true
}

func multipartHeaderLineEnd(body string, start, end int) int {
	if start < 0 || end < start || end > len(body) {
		return start
	}
	if relative := strings.IndexByte(body[start:end], '\n'); relative >= 0 {
		return start + relative + 1
	}
	return end
}

func trimMultipartBoundaryNewline(body string, valueStart, valueEnd int) int {
	if valueEnd <= valueStart || valueEnd > len(body) {
		return valueEnd
	}
	if valueEnd-valueStart >= 2 && body[valueEnd-2:valueEnd] == "\r\n" {
		return valueEnd - 2
	}
	if body[valueEnd-1] == '\n' {
		return valueEnd - 1
	}
	return valueEnd
}

// multipartFieldSensitive considers every bounded Content-Disposition header
// and every name parameter within it. Duplicate headers and duplicate
// parameters are ambiguous input; allowing the first safe declaration to hide
// a later credential declaration would leak the part body.
func multipartFieldSensitive(headerBlock string, sensitiveName func(string) bool) bool {
	for _, rawValue := range multipartContentDispositionValues(headerBlock) {
		trimmed := strings.TrimSpace(rawValue)
		mediaType, params, err := mime.ParseMediaType(trimmed)
		if err == nil {
			if !strings.EqualFold(mediaType, "form-data") {
				continue
			}
			if sensitiveName(params["name"]) {
				return true
			}
		} else if !multipartFormDataPrefix(trimmed) {
			continue
		}

		// ParseMediaType rejects duplicate parameters and malformed/truncated
		// quoting. Scan every bounded name declaration as a fail-closed fallback
		// instead of selecting only the first one.
		for _, match := range multipartNameFallback.FindAllStringSubmatch(rawValue, -1) {
			if len(match) != 4 {
				continue
			}
			for _, candidate := range match[1:] {
				candidate = strings.TrimSpace(candidate)
				if candidate == "" {
					continue
				}
				if sensitiveName(candidate) {
					return true
				}
				// A truncated quote is part of the malformed token captured by
				// the unquoted fallback. Strip only edge quotes for
				// classification; the original header bytes remain untouched.
				if fields := strings.Fields(candidate); len(fields) > 0 &&
					sensitiveName(strings.Trim(fields[0], `"'`)) {
					return true
				}
			}
		}
	}
	return false
}

func multipartFormDataPrefix(value string) bool {
	token := value
	if end := strings.IndexAny(token, ";\t "); end >= 0 {
		token = token[:end]
	}
	return strings.EqualFold(strings.TrimSpace(token), "form-data")
}

func multipartContentDispositionValues(headerBlock string) []string {
	values := make([]string, 0, 1)
	var unfolded strings.Builder
	collecting := false
	flush := func() {
		if !collecting {
			return
		}
		values = append(values, strings.TrimSpace(unfolded.String()))
		unfolded.Reset()
		collecting = false
	}
	lineStart := 0
	for lineStart < len(headerBlock) {
		lineEnd := strings.IndexByte(headerBlock[lineStart:], '\n')
		if lineEnd < 0 {
			lineEnd = len(headerBlock)
		} else {
			lineEnd += lineStart
		}
		line := strings.TrimSuffix(headerBlock[lineStart:lineEnd], "\r")
		continuation := len(line) > 0 && (line[0] == ' ' || line[0] == '\t')
		if continuation {
			if collecting {
				if folded := strings.TrimSpace(line); folded != "" {
					if unfolded.Len() > 0 {
						unfolded.WriteByte(' ')
					}
					unfolded.WriteString(folded)
				}
			}
			if lineEnd >= len(headerBlock) {
				break
			}
			lineStart = lineEnd + 1
			continue
		}
		flush()
		name, rawValue, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(name), "Content-Disposition") {
			collecting = true
			unfolded.WriteString(strings.TrimSpace(rawValue))
		}
		if lineEnd >= len(headerBlock) {
			break
		}
		lineStart = lineEnd + 1
	}
	flush()
	return values
}

// urlTokenLooksSensitive reports whether a URL query value or bare segment is
// credential-shaped, checking the percent-decoded form so encoded secrets are not
// missed. It reuses the same gated heuristics as bare-token body redaction, so a
// plain low-entropy value (a page number, a country code) is preserved.
func urlTokenLooksSensitive(token string) bool {
	if token == "" {
		return false
	}
	decoded := token
	if unescaped, err := url.QueryUnescape(token); err == nil {
		decoded = unescaped
	}
	return looksLikeJWT(decoded) || looksSensitiveToken(decoded)
}

// URLTokenSensitive reports whether a decoded or percent-encoded URL component
// has the same credential shape used by URL scrubbing. Importers use this to
// govern values before placing them into executable artifacts.
func URLTokenSensitive(token string) bool {
	return urlTokenLooksSensitive(token)
}

func redactJWTs(value string) string {
	return jwtPattern.ReplaceAllStringFunc(value, func(candidate string) string {
		if looksLikeJWT(candidate) {
			return Redacted
		}
		return candidate
	})
}

// redactBareTokens redacts JWTs and high-entropy secret-shaped runs that appear
// as bare values (not inside a recognized named field). Both are gated on a
// credential-shape heuristic so structural look-alikes — plain lowercase
// hostnames like dashboard.internal.example (JWT shape) and low-entropy IDs —
// are preserved, keeping scrubbed artifacts usable as evidence and re-import
// inputs while still removing real tokens.
func redactBareTokens(value string) string {
	value = redactJWTs(value)
	matches := highEntropyToken.FindAllStringIndex(value, -1)
	if len(matches) == 0 {
		return value
	}
	var out strings.Builder
	out.Grow(len(value))
	last := 0
	for _, match := range matches {
		start, end := match[0], match[1]
		out.WriteString(value[last:start])
		candidate := value[start:end]
		// The token class includes '/', so a site-relative path
		// (/lightning/r/Account/<id>/view) matches whole and reads as one
		// high-entropy run. A path that siteRelativePath accepts keeps its
		// bytes; its segments were each checked for credential shape.
		if start > 0 && value[start-1] == '/' && siteRelativePath("/"+candidate) {
			out.WriteString(candidate)
		} else {
			out.WriteString(redactBareToken(candidate))
		}
		last = end
	}
	out.WriteString(value[last:])
	return out.String()
}

func redactBareToken(candidate string) string {
	if canonicalUUID.MatchString(candidate) {
		// A canonical UUID is an identifier, not a credential, and this
		// package's whole point is that scrubbed artifacts stay usable as
		// evidence. It only reaches this heuristic at all because '-' is in
		// highEntropyToken's class, and it sits right at the threshold: a
		// UUID's alphabet is 16 hex digits plus the hyphen, so its entropy
		// cannot exceed log2(17) ~= 4.09 against a >= 4.0 cutoff. Measured
		// over 200,000 random v4 UUIDs, 6 crossed the line - 0.003%. That is
		// not protection, it is a dice roll: the same run id is preserved in
		// one run and blanked in the next, which makes every UUID-carrying
		// response unreliable as evidence and produces flakes that cannot be
		// reproduced on demand.
		//
		// Nothing is unprotected by this. The platform's UUID-shaped handles
		// (owner/claim/transition/attestation tokens) are redacted by NAME
		// via SensitiveName, deterministically, and real secrets are
		// registered as exact values by the engine. This exemption is scoped
		// to the bare-token entropy heuristic: a UUID under a sensitive key,
		// or one registered as an exact secret value, is still redacted, and
		// a longer token that merely contains a UUID is not exempt because
		// the whole match must be the UUID.
		return candidate
	}
	if looksSensitiveToken(candidate) {
		return Redacted
	}
	return candidate
}

// looksLikeJWT reports whether a three-segment dotted match is a real JWT rather
// than a coincidental hostname. Real JWTs are base64url encodings of JSON, so
// the concatenated segments carry mixed case and digits at high entropy; a plain
// hostname (all lowercase, no digits) does not, so it is preserved.
func looksLikeJWT(candidate string) bool {
	return looksSensitiveToken(strings.ReplaceAll(candidate, ".", ""))
}

func redactSensitiveJSONNamed(value string, names func(string) bool) (string, bool, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return value, false, false
	}
	var parsed any
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.UseNumber()
	if err := decoder.Decode(&parsed); err != nil {
		return value, false, false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return value, false, false
	}
	if !redactSensitiveJSONNodeNamed(parsed, names) {
		return value, false, true
	}
	out, err := json.Marshal(parsed)
	if err != nil {
		return value, false, true
	}
	return string(out), true, true
}

func redactJSONFallbackFields(value string, sensitiveName func(string) bool) string {
	// Every JSON-ish field recognizer requires both a quoted key and a colon.
	// Most review metadata scalars are labels, paths, or plain source lines;
	// avoid four regexp scans when that syntax cannot occur.
	if sensitiveName == nil || !strings.Contains(value, `"`) || !strings.Contains(value, ":") {
		return value
	}
	// Handle invalid bare scalars first. The ordinary fallback expression can
	// otherwise consume only a valid-looking prefix (for example 123 from
	// 123abc) and leave the remainder of a credential visible.
	value = redactMalformedJSONBareScalars(value, sensitiveName)
	// A syntactically closed quoted prefix is not a complete JSON value unless
	// the next non-space byte is a structural delimiter. Redact malformed
	// suffixes before the ordinary fallback can preserve them.
	value = redactMalformedJSONStrings(value, sensitiveName)
	// Keep the capture offsets from the first scan. Re-running the complete
	// field expression inside every replacement callback scans large escaped
	// source strings twice and allocates a second set of captures per field.
	spans := make([]redactionSpan, 0, 1)
	for _, match := range jsonFallbackFieldPattern.FindAllStringSubmatchIndex(value, -1) {
		name, err := unquoteJSONFieldName(value, match[4], match[5])
		if err == nil && sensitiveName(name) {
			spans = append(spans, redactionSpan{start: match[6], end: match[7]})
		}
	}
	value = applyRedactionSpansWithReplacement(value, spans, `"`+Redacted+`"`)
	return redactJSONCompoundFields(value, sensitiveName)
}

// redactMalformedJSONBareScalars fails closed once a sensitive JSON-ish
// key-and-colon pair is established but the following value is neither a
// quoted string, compound value, nor a complete JSON scalar. Its scan is
// bounded by the next top-level value delimiter (or EOF), preserving the
// delimiter and trailing formatting whitespace.
func redactMalformedJSONBareScalars(value string, sensitiveName func(string) bool) string {
	matches := jsonAnyFieldStart.FindAllStringSubmatchIndex(value, -1)
	spans := make([]redactionSpan, 0, 1)
	coveredThrough := 0
	for _, match := range matches {
		if len(match) != 6 {
			continue
		}
		name, err := unquoteJSONFieldName(value, match[4], match[5])
		if err != nil || !sensitiveName(name) {
			continue
		}
		valueStart := match[1]
		if valueStart < coveredThrough || valueStart >= len(value) {
			continue
		}
		switch value[valueStart] {
		case '"', '{', '[':
			continue
		}

		valueEnd := malformedJSONScalarBoundary(value, valueStart)
		trimmedEnd := valueEnd
		for trimmedEnd > valueStart && isJSONSpace(value[trimmedEnd-1]) {
			trimmedEnd--
		}
		if trimmedEnd <= valueStart {
			continue
		}
		raw := value[valueStart:trimmedEnd]
		if raw == "true" || raw == "false" || raw == "null" ||
			jsonFallbackScalar.MatchString(raw) {
			continue
		}
		spans = append(spans, redactionSpan{start: valueStart, end: trimmedEnd})
		coveredThrough = valueEnd
	}
	return applyRedactionSpans(value, spans)
}

func malformedJSONScalarBoundary(value string, start int) int {
	inString := false
	escaped := false
	for index := start; index < len(value); index++ {
		ch := value[index]
		if inString {
			switch {
			case escaped:
				escaped = false
			case ch == '\\':
				escaped = true
			case ch == '"':
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case ',', '}', ']':
			return index
		}
	}
	return len(value)
}

func isJSONSpace(ch byte) bool {
	switch ch {
	case ' ', '\t', '\r', '\n':
		return true
	default:
		return false
	}
}

func redactMalformedJSONStrings(value string, sensitiveName func(string) bool) string {
	matches := jsonStringFieldStart.FindAllStringSubmatchIndex(value, -1)
	spans := make([]redactionSpan, 0, 1)
	coveredThrough := 0
	for _, match := range matches {
		if len(match) != 6 {
			continue
		}
		name, err := unquoteJSONFieldName(value, match[4], match[5])
		if err != nil || !sensitiveName(name) {
			continue
		}
		valueStart := match[1]
		quoteStart := valueStart - 1
		if quoteStart < coveredThrough || quoteStart < 0 {
			continue
		}
		closingQuote, closed := closingJSONStringQuote(value, valueStart)
		valueEnd := len(value)
		if closed {
			afterValue := closingQuote + 1
			for afterValue < len(value) && isJSONSpace(value[afterValue]) {
				afterValue++
			}
			if afterValue == len(value) ||
				value[afterValue] == ',' ||
				value[afterValue] == '}' ||
				value[afterValue] == ']' {
				continue
			}
			valueEnd = malformedJSONStringBoundary(value, afterValue)
		}
		spans = append(spans, redactionSpan{start: quoteStart, end: valueEnd})
		coveredThrough = valueEnd
		if valueEnd == len(value) {
			break
		}
	}
	return applyRedactionSpansWithReplacement(value, spans, `"`+Redacted+`"`)
}

// malformedJSONStringBoundary returns the next delimiter that can safely begin
// another JSON field or close the surrounding structure. Quotes are already
// contradictory once this scan starts, so blindly toggling an in-string state
// would let an attacker hide the real next-field comma behind an extra quote.
func malformedJSONStringBoundary(value string, start int) int {
	for index := start; index < len(value); index++ {
		switch value[index] {
		case ',':
			if jsonFieldAtStart.MatchString(value[index+1:]) {
				return index
			}
		case '}', ']':
			after := index + 1
			for after < len(value) && isJSONSpace(value[after]) {
				after++
			}
			if after == len(value) ||
				value[after] == ',' ||
				value[after] == '}' ||
				value[after] == ']' {
				return index
			}
		}
	}
	return len(value)
}

// redactJSONCompoundFields handles JSON-ish payloads that fail strict parsing
// while a sensitive field owns an object or array value. The scalar fallback
// above cannot associate `"password":{...` with its nested content. Preserve a
// complete compound boundary when one can be found; otherwise redact through
// EOF so a truncated credential container cannot leak.
func redactJSONCompoundFields(value string, sensitiveName func(string) bool) string {
	matches := jsonAnyFieldStart.FindAllStringSubmatchIndex(value, -1)
	spans := make([]redactionSpan, 0, 1)
	coveredThrough := 0
	for _, match := range matches {
		if len(match) != 6 {
			continue
		}
		name, err := unquoteJSONFieldName(value, match[4], match[5])
		if err != nil || !sensitiveName(name) {
			continue
		}
		valueStart := match[1]
		if valueStart < coveredThrough ||
			valueStart >= len(value) ||
			(value[valueStart] != '{' && value[valueStart] != '[') {
			continue
		}
		valueEnd, closed := closingJSONCompound(value, valueStart)
		spans = append(spans, redactionSpan{start: valueStart, end: valueEnd})
		coveredThrough = valueEnd
		if !closed {
			break
		}
	}
	return applyRedactionSpans(value, spans)
}

func closingJSONCompound(value string, start int) (int, bool) {
	if start < 0 || start >= len(value) || (value[start] != '{' && value[start] != '[') {
		return start, false
	}
	stack := []byte{value[start]}
	inString := false
	escaped := false
	for index := start + 1; index < len(value); index++ {
		ch := value[index]
		if inString {
			switch {
			case escaped:
				escaped = false
			case ch == '\\':
				escaped = true
			case ch == '"':
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{', '[':
			stack = append(stack, ch)
		case '}', ']':
			open := stack[len(stack)-1]
			if (open == '{' && ch != '}') || (open == '[' && ch != ']') {
				return len(value), false
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return index + 1, true
			}
		}
	}
	return len(value), false
}

func closingJSONStringQuote(value string, start int) (int, bool) {
	escaped := false
	for index := start; index < len(value); index++ {
		switch {
		case escaped:
			escaped = false
		case value[index] == '\\':
			escaped = true
		case value[index] == '"':
			return index, true
		}
	}
	return 0, false
}

func redactSensitiveJSONNodeNamed(node any, names func(string) bool) bool {
	changed := false
	switch typed := node.(type) {
	case map[string]any:
		for key, value := range typed {
			if names(key) {
				redacted, valueChanged := redactSensitiveJSONSecretValue(value)
				if valueChanged {
					typed[key] = redacted
					changed = true
				}
				continue
			}
			if redactSensitiveJSONNodeNamed(value, names) {
				changed = true
			}
		}
	case []any:
		for _, item := range typed {
			if redactSensitiveJSONNodeNamed(item, names) {
				changed = true
			}
		}
	}
	return changed
}

func redactSensitiveJSONSecretValue(node any) (any, bool) {
	switch typed := node.(type) {
	case string:
		if typed == Redacted {
			return typed, false
		}
		return Redacted, true
	case map[string]any:
		changed := false
		for key, value := range typed {
			redacted, valueChanged := redactSensitiveJSONSecretValue(value)
			if valueChanged {
				typed[key] = redacted
				changed = true
			}
		}
		return typed, changed
	case []any:
		changed := false
		for i, item := range typed {
			redacted, valueChanged := redactSensitiveJSONSecretValue(item)
			if valueChanged {
				typed[i] = redacted
				changed = true
			}
		}
		return typed, changed
	default:
		return Redacted, true
	}
}

// HAR scrubs a HAR document: request/response headers and cookies, post data,
// query strings, and URLs across every entry, plus response bodies via the
// built-in and custom patterns. Unknown HAR fields are preserved verbatim.
// The returned document is always re-marshaled; the input is not modified.
//
// Invalid ExtraPatterns are skipped (the built-in protections still apply);
// callers that need to surface a typo'd custom pattern should use HARWithErrors.
func HAR(data []byte, policy Policy) ([]byte, error) {
	out, _, err := HARWithErrors(data, policy)
	return out, err
}

// HARWithErrors is HAR plus the invalid-ExtraPatterns errors collected once at
// policy-compile time, so an operator with a typo'd PII rule gets feedback
// instead of silently believing data is redacted. patternErrs is non-nil only
// when a custom pattern failed to compile; the built-in redaction always runs.
func HARWithErrors(data []byte, policy Policy) (scrubbed []byte, patternErrs []error, err error) {
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, nil, fmt.Errorf("parse HAR for scrubbing: %w", err)
	}
	log, _ := doc["log"].(map[string]any)
	singleEntry := false
	if log == nil {
		if _, hasRequest := doc["request"]; hasRequest {
			log = map[string]any{"entries": []any{doc}}
			singleEntry = true
		}
	}
	if log == nil {
		return nil, nil, fmt.Errorf("HAR document has no log section")
	}
	cp, patternErrs := policy.compile()
	entries, _ := log["entries"].([]any)
	for _, rawEntry := range entries {
		entry, ok := rawEntry.(map[string]any)
		if !ok {
			continue
		}
		cp.scrubHAREntry(entry)
	}
	if singleEntry {
		doc["_apexloadSensitivity"] = SensitivityScrubbed
	} else {
		annotateScrubbed(log)
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, patternErrs, err
	}
	return out, patternErrs, nil
}

func (cp compiledPolicy) scrubHAREntry(entry map[string]any) {
	if request, ok := entry["request"].(map[string]any); ok {
		cp.scrubNameValueList(request, "headers")
		cp.scrubNameValueList(request, "cookies")
		cp.scrubNameValueList(request, "queryString")
		if rawURL, ok := request["url"].(string); ok {
			request["url"] = cp.valueURL(rawURL)
		}
		if postData, ok := request["postData"].(map[string]any); ok {
			cp.scrubHARBody(entry, postData)
			cp.scrubNameValueList(postData, "params")
		}
	}
	if response, ok := entry["response"].(map[string]any); ok {
		cp.scrubNameValueList(response, "headers")
		cp.scrubNameValueList(response, "cookies")
		if content, ok := response["content"].(map[string]any); ok {
			cp.scrubHARBody(entry, content)
		}
	}
	cp.scrubWebSocketMessages(entry, "_webSocketMessages")
	cp.scrubWebSocketMessages(entry, "websocket_messages")
}

func (cp compiledPolicy) scrubHARBody(entry, container map[string]any) {
	text, ok := container["text"].(string)
	if !ok {
		return
	}
	textualMIME, knownMIME := classifyHARBodyMIME(container["mimeType"])
	encoding, _ := container["encoding"].(string)
	if !strings.EqualFold(strings.TrimSpace(encoding), "base64") {
		if knownMIME && !textualMIME {
			return
		}
		container["text"] = cp.value(redactBodyAssignments(text))
		return
	}
	decoded, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		// Malformed base64 is retained unless its visible representation itself
		// matches a sensitive pattern. In that case retain a valid encoded marker
		// and an explicit artifact diagnostic instead of malformed secret bytes.
		if cp.value(text) != text {
			container["text"] = base64.StdEncoding.EncodeToString([]byte(Redacted))
			container["encoding"] = "base64"
			appendHARScrubDiagnostic(entry, "malformed base64 body containing sensitive content was replaced")
		}
		return
	}
	if knownMIME && !textualMIME {
		// A successfully decoded printable binary body is still binary. Do not
		// let token-shaped bytes inside an octet stream change the captured
		// payload that replay/import must preserve byte-for-byte.
		return
	}
	if !utf8.Valid(decoded) || (!knownMIME && !isTextualHARBody(decoded)) {
		return
	}
	scrubbed := cp.value(redactBodyAssignments(string(decoded)))
	container["text"] = base64.StdEncoding.EncodeToString([]byte(scrubbed))
	container["encoding"] = "base64"
}

// classifyHARBodyMIME returns whether a recognized media type is textual and
// whether the classification is authoritative. Vendor JSON/XML suffixes are
// textual, while well-known binary families remain binary even when their bytes
// happen to be valid, mostly printable UTF-8. Multipart and unknown application
// subtypes stay ambiguous because they may contain either kind of payload.
func classifyHARBodyMIME(raw any) (textual, known bool) {
	value, _ := raw.(string)
	value = strings.TrimSpace(value)
	if value == "" {
		return false, false
	}
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil {
		return false, false
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if strings.HasPrefix(mediaType, "text/") ||
		strings.HasSuffix(mediaType, "+json") ||
		strings.HasSuffix(mediaType, "+xml") {
		return true, true
	}
	switch mediaType {
	case "application/json", "application/xml",
		"application/x-www-form-urlencoded",
		"application/javascript", "application/ecmascript",
		"application/graphql", "application/sql",
		"application/yaml", "application/x-yaml", "application/toml",
		"application/x-ndjson", "application/json-seq":
		return true, true
	case "application/octet-stream", "application/pdf",
		"application/zip", "application/gzip", "application/x-gzip",
		"application/x-7z-compressed", "application/vnd.rar", "application/x-rar-compressed",
		"application/x-tar", "application/wasm",
		"application/cbor", "application/msgpack", "application/x-msgpack",
		"application/protobuf", "application/x-protobuf":
		return false, true
	}
	for _, prefix := range []string{"image/", "audio/", "video/", "font/"} {
		if strings.HasPrefix(mediaType, prefix) {
			return false, true
		}
	}
	return false, false
}

func isTextualHARBody(data []byte) bool {
	if len(data) == 0 || !utf8.Valid(data) {
		return len(data) == 0
	}
	printable := 0
	total := 0
	for _, value := range string(data) {
		total++
		if unicode.IsPrint(value) || value == '\n' || value == '\r' || value == '\t' {
			printable++
		}
	}
	return total == 0 || printable*100/total >= 90
}

func appendHARScrubDiagnostic(entry map[string]any, message string) {
	if entry == nil || message == "" {
		return
	}
	values, _ := entry["_apexloadScrubDiagnostics"].([]any)
	entry["_apexloadScrubDiagnostics"] = append(values, message)
}

// scrubNameValueList handles HAR's [{name, value}] collections. Cookie
// collections are fully redacted; for headers only sensitive names are
// redacted; query/post params are redacted when the name matches the
// sensitive-parameter set. It reuses the policy's pre-compiled custom rules.
func (cp compiledPolicy) scrubNameValueList(parent map[string]any, key string) {
	items, _ := parent[key].([]any)
	for _, rawItem := range items {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		name, _ := item["name"].(string)
		value, _ := item["value"].(string)
		switch key {
		case "cookies":
			if !cp.policy.KeepCookies {
				item["value"] = Redacted
			}
		case "headers":
			if cp.policy.SensitiveHeader(name) {
				item["value"] = Redacted
			} else {
				item["value"] = cp.value(value)
			}
		default: // queryString, params
			if SensitiveName(name) {
				item["value"] = Redacted
			} else if key == "queryString" && PublicCacheKey(name, value) {
				// A public cache key skips only the credential-shape
				// heuristic; the policy's own rules still apply.
				item["value"] = cp.applyRules(value)
			} else {
				item["value"] = cp.value(value)
			}
		}
	}
}

func (cp compiledPolicy) scrubWebSocketMessages(entry map[string]any, key string) {
	messages, _ := entry[key].([]any)
	for _, rawMessage := range messages {
		message, ok := rawMessage.(map[string]any)
		if !ok {
			continue
		}
		if data, ok := message["data"].(string); ok {
			message["data"] = cp.value(data)
		}
		if payload, ok := message["payload"].(string); ok {
			message["payload"] = cp.value(payload)
		}
	}
}

func looksSensitiveToken(value string) bool {
	if len(value) < 24 {
		return false
	}
	hasLetter := false
	hasDigit := false
	for _, ch := range value {
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z':
			hasLetter = true
		case ch >= '0' && ch <= '9':
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return false
	}
	return shannonEntropy(value) >= 4.0
}

func shannonEntropy(value string) float64 {
	if value == "" {
		return 0
	}
	counts := make(map[rune]float64)
	for _, ch := range value {
		counts[ch]++
	}
	length := float64(len([]rune(value)))
	entropy := 0.0
	for _, count := range counts {
		p := count / length
		entropy -= p * math.Log2(p)
	}
	return entropy
}

// Sensitivity labels for artifact metadata, surfaced in API/UI responses so
// reviewers know whether an artifact passed through scrub-on-write.
const (
	SensitivityScrubbed = "scrubbed"
	SensitivityRaw      = "raw_contains_secrets"
)

// annotateScrubbed marks the HAR log so consumers can verify the artifact
// passed through scrub-on-write.
func annotateScrubbed(log map[string]any) {
	log["_apexloadSensitivity"] = SensitivityScrubbed
}

// HARSensitivity reads the sensitivity label from a HAR document, returning
// SensitivityRaw when the artifact never passed through scrub-on-write.
func HARSensitivity(data []byte) string {
	var doc struct {
		Sensitivity string `json:"_apexloadSensitivity"`
		Log         struct {
			Sensitivity string `json:"_apexloadSensitivity"`
		} `json:"log"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return SensitivityRaw
	}
	if doc.Log.Sensitivity == SensitivityScrubbed || doc.Sensitivity == SensitivityScrubbed {
		return SensitivityScrubbed
	}
	return SensitivityRaw
}
