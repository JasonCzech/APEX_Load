package dsl

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// soapWSSecurityTemplatePattern finds {{...}} tokens in WS-Security
// credentials. The adapter reads them once per VUser and only the platform
// secret store resolves there, so any other token would be sent literally.
var soapWSSecurityTemplatePattern = regexp.MustCompile(`\{\{([^{}]*)\}\}`)

func validateSOAPScriptIssues(script *Script) []string {
	var issues []string

	if version := strings.TrimSpace(script.Config.SOAP.Version); version != "" && version != "1.1" && version != "1.2" {
		issues = append(issues, "config.soap.version must be 1.1 or 1.2")
	}

	if ws := script.Config.SOAP.WSSecurity; ws != nil {
		if token := ws.UsernameToken; token != nil {
			if strings.TrimSpace(token.Username) == "" {
				issues = append(issues, "config.soap.ws_security.username_token.username is required")
			}
			if strings.TrimSpace(token.Password) == "" {
				issues = append(issues, "config.soap.ws_security.username_token.password is required")
			}
			for _, field := range []struct{ path, value string }{
				{"config.soap.ws_security.username_token.username", token.Username},
				{"config.soap.ws_security.username_token.password", token.Password},
			} {
				if expression, ok := soapWSSecurityUnresolvedTemplate(field.value); ok {
					issues = append(issues, fmt.Sprintf("%s: template {{%s}} is not resolved here and would be sent literally; use a literal value or a {{secret.NAME}} reference", field.path, expression))
				}
			}
			if passwordType := strings.TrimSpace(token.PasswordType); passwordType != "" && passwordType != "text" && passwordType != "digest" {
				issues = append(issues, "config.soap.ws_security.username_token.password_type must be text or digest")
			}
		}
		if timestamp := ws.Timestamp; timestamp != nil && timestamp.TTLSeconds < 0 {
			issues = append(issues, "config.soap.ws_security.timestamp.ttl_seconds must be zero or greater")
		}
	}

	prefixes := make([]string, 0, len(script.Config.SOAP.Namespaces))
	for prefix := range script.Config.SOAP.Namespaces {
		prefixes = append(prefixes, prefix)
	}
	sort.Strings(prefixes)
	for _, prefix := range prefixes {
		if issue := soapNamespacePrefixIssue(prefix); issue != "" {
			issues = append(issues, fmt.Sprintf("config.soap.namespaces: prefix %q %s", prefix, issue))
		}
		if strings.TrimSpace(script.Config.SOAP.Namespaces[prefix]) == "" {
			issues = append(issues, fmt.Sprintf("config.soap.namespaces: prefix %q needs a namespace URI", prefix))
		}
	}

	visitScriptActions(script, func(path string, action Action) {
		if action.SOAP == nil {
			return
		}
		if bodyMode := strings.TrimSpace(action.SOAP.BodyMode); bodyMode != "" && bodyMode != "raw_xml" && bodyMode != "generated" {
			issues = append(issues, fmt.Sprintf("%s: soap.body_mode must be raw_xml or generated", actionLabel(path, action)))
		}
	})

	return issues
}

// soapWSSecurityUnresolvedTemplate returns the first {{...}} expression that
// is not a {{secret.NAME}} reference.
func soapWSSecurityUnresolvedTemplate(value string) (string, bool) {
	for _, match := range soapWSSecurityTemplatePattern.FindAllStringSubmatch(value, -1) {
		expression := strings.TrimSpace(match[1])
		if strings.HasPrefix(expression, "secret.") && strings.TrimSpace(strings.TrimPrefix(expression, "secret.")) != "" {
			continue
		}
		return expression, true
	}
	return "", false
}

// soapNamespacePrefixIssue checks a prefix written as xmlns:PREFIX on the
// generated envelope: it must be an XML NCName and not a reserved prefix.
func soapNamespacePrefixIssue(prefix string) string {
	if !isXMLNCName(prefix) {
		return "must be an XML name without spaces or colons"
	}
	if strings.EqualFold(prefix, "xmlns") || strings.EqualFold(prefix, "xml") {
		return "is reserved by XML"
	}
	return ""
}

func isXMLNCName(name string) bool {
	for index, r := range name {
		switch {
		case r == '_' || unicode.IsLetter(r):
		case index > 0 && (r == '-' || r == '.' || unicode.IsDigit(r) || unicode.IsMark(r)):
		default:
			return false
		}
	}
	return name != ""
}
