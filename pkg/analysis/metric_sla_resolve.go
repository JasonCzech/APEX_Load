package analysis

import "sort"

// MetricSLAResolution is the set of SLAs in force for a run, plus the parts
// of the scenario layer that could not apply.
type MetricSLAResolution struct {
	SLAs []ResolvedMetricSLA `json:"slas"`
	// OrphanedOverrides name overrides whose default no longer exists.
	OrphanedOverrides []string `json:"orphaned_overrides,omitempty"`
	// ShadowedAdditional name scenario SLAs dropped because a system default
	// now uses the same id (a default created after the scenario was saved).
	ShadowedAdditional []string `json:"shadowed_additional,omitempty"`
}

// ResolveMetricSLAs merges system defaults with a scenario layer into the SLAs
// in force for a run. Enabled defaults come first in settings order, then the
// scenario's own enabled SLAs in stored order. Ids are unique in the result:
// override ids that name no default are reported as orphaned and scenario
// SLAs that share a default's id are reported as shadowed, never failing.
func ResolveMetricSLAs(defaults []MetricSLA, layer *MetricSLAConfig) MetricSLAResolution {
	var out MetricSLAResolution
	out.SLAs = make([]ResolvedMetricSLA, 0, len(defaults))
	known := make(map[string]bool, len(defaults))
	for _, def := range defaults {
		if known[def.ID] {
			continue
		}
		known[def.ID] = true
		if !def.Enabled {
			continue
		}
		entry := ResolvedMetricSLA{MetricSLA: CloneMetricSLA(def), Provenance: MetricSLAProvenanceSystemDefault}
		if layer != nil {
			if override, ok := layer.Overrides[def.ID]; ok {
				if override.Disabled != nil && *override.Disabled {
					continue
				}
				if override.Comparator != nil {
					entry.Comparator = *override.Comparator
					entry.OverriddenFields = append(entry.OverriddenFields, "comparator")
				}
				if override.Threshold != nil {
					entry.Threshold = *override.Threshold
					entry.OverriddenFields = append(entry.OverriddenFields, "threshold")
				}
				if override.Severity != nil {
					entry.Severity = *override.Severity
					entry.OverriddenFields = append(entry.OverriddenFields, "severity")
				}
				if len(entry.OverriddenFields) > 0 {
					entry.Provenance = MetricSLAProvenanceScenarioOverride
				}
			}
		}
		out.SLAs = append(out.SLAs, entry)
	}
	if layer == nil {
		return out
	}
	for id := range layer.Overrides {
		if !known[id] {
			out.OrphanedOverrides = append(out.OrphanedOverrides, id)
		}
	}
	sort.Strings(out.OrphanedOverrides)
	seen := make(map[string]bool, len(layer.Additional))
	for _, sla := range layer.Additional {
		if known[sla.ID] {
			out.ShadowedAdditional = append(out.ShadowedAdditional, sla.ID)
			continue
		}
		if !sla.Enabled || seen[sla.ID] {
			continue
		}
		seen[sla.ID] = true
		out.SLAs = append(out.SLAs, ResolvedMetricSLA{MetricSLA: CloneMetricSLA(sla), Provenance: MetricSLAProvenanceScenario})
	}
	if len(out.SLAs) > MaxResolvedMetricSLAs {
		out.SLAs = out.SLAs[:MaxResolvedMetricSLAs]
	}
	return out
}
