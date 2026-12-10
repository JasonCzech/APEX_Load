package analysis

import (
	"slices"
	"time"
)

// RunMetricSLAFreeze is the metric SLA set a run is judged by, resolved once
// when the run is admitted. A nil freeze means the run predates metric SLAs;
// a freeze with an empty list means none applied.
type RunMetricSLAFreeze struct {
	FrozenAt         time.Time           `json:"frozen_at"`
	SettingsRevision string              `json:"settings_revision,omitempty"`
	SLAs             []ResolvedMetricSLA `json:"slas"`
	// OrphanedOverrides are scenario overrides whose default no longer exists.
	OrphanedOverrides []string `json:"orphaned_overrides,omitempty"`
	// ShadowedAdditional are scenario SLAs set aside because a system default
	// uses the same id; the default is judged instead.
	ShadowedAdditional []string `json:"shadowed_additional,omitempty"`
}

// MetricSLAEvaluation marks that a run's metric SLAs were judged. Results are
// written once: a manifest that carries it is never re-evaluated.
type MetricSLAEvaluation struct {
	EvaluatedAt time.Time `json:"evaluated_at"`
	WindowStart time.Time `json:"window_start,omitzero"`
	WindowEnd   time.Time `json:"window_end,omitzero"`
	SLAs        int       `json:"slas"`
	Results     int       `json:"results"`
}

// FreezeMetricSLAs resolves defaults with a run's scenario layer into the set
// the run is judged by. It never returns nil.
func FreezeMetricSLAs(defaults []MetricSLA, layer *MetricSLAConfig, at time.Time, settingsRevision string) *RunMetricSLAFreeze {
	resolution := ResolveMetricSLAs(defaults, layer)
	freeze := &RunMetricSLAFreeze{
		FrozenAt:           at.UTC(),
		SettingsRevision:   settingsRevision,
		SLAs:               CloneResolvedMetricSLAs(resolution.SLAs),
		OrphanedOverrides:  slices.Clone(resolution.OrphanedOverrides),
		ShadowedAdditional: slices.Clone(resolution.ShadowedAdditional),
	}
	if freeze.SLAs == nil {
		freeze.SLAs = []ResolvedMetricSLA{}
	}
	return freeze
}

// CloneRunMetricSLAFreeze deep-copies a freeze.
func CloneRunMetricSLAFreeze(in *RunMetricSLAFreeze) *RunMetricSLAFreeze {
	if in == nil {
		return nil
	}
	out := *in
	out.SLAs = CloneResolvedMetricSLAs(in.SLAs)
	if out.SLAs == nil {
		out.SLAs = []ResolvedMetricSLA{}
	}
	out.OrphanedOverrides = slices.Clone(in.OrphanedOverrides)
	out.ShadowedAdditional = slices.Clone(in.ShadowedAdditional)
	return &out
}

// CloneMetricSLAResults deep-copies results.
func CloneMetricSLAResults(in []MetricSLAResult) []MetricSLAResult {
	if in == nil {
		return nil
	}
	out := make([]MetricSLAResult, len(in))
	for i, r := range in {
		out[i] = r
		out[i].SLA = CloneResolvedMetricSLAs([]ResolvedMetricSLA{r.SLA})[0]
		out[i].Observed = cloneFloatPtr(r.Observed)
		if r.Series != nil {
			out[i].Series = make([]MetricSLASeriesResult, len(r.Series))
			for j, s := range r.Series {
				s.Dimensions = cloneStringMap(s.Dimensions)
				s.Observed = cloneFloatPtr(s.Observed)
				out[i].Series[j] = s
			}
		}
	}
	return out
}

func cloneFloatPtr(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
