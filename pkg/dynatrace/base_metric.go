package dynatrace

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
