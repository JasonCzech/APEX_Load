package dynatrace

import "regexp"

// oneEntity is a filter that leaves one host, process or pod.
var oneEntity = regexp.MustCompile(`^\s*(?:and\(\s*)?eq\(\s*"?dt\.entity\.(?:host|process_group_instance|container_group_instance|kubernetes_node|cloud_application_instance)"?\s*,`)

// Merged reports whether a frozen selector makes one series of several that it
// did not filter down to one host, process or pod.
func Merged(selector string) bool {
	transforms, err := selectorTransforms(selector)
	if err != nil {
		return false
	}
	merged := false
	for _, transform := range transforms {
		switch transform.name {
		case "filter":
			if oneEntity.MatchString(transform.argument) {
				return false
			}
		case "splitBy", "merge":
			merged = true
		}
	}
	return merged
}

// BaseMetric reads the metric key a frozen selector queries and whether its
// value is still the metric's own: not a rate or a sum, nor in another unit.
// It reports false for a selector that counts samples, or cannot be read,
// which says nothing about the metric.
func BaseMetric(selector string) (key string, own, ok bool) {
	key, err := baseMetricID(selector)
	if err != nil {
		return "", false, false
	}
	transforms, err := selectorTransforms(selector)
	if err != nil {
		return "", false, false
	}
	own = true
	for _, transform := range transforms {
		switch transform.name {
		case "count":
			return "", false, false
		case "sum", "rate", "toUnit", "setUnit":
			own = false
		}
	}
	return key, own, true
}
