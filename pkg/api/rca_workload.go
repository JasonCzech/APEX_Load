package api

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/rca"
)

// BaselineWorkloadQualification is the comparison's workload block: the
// current run's offered workload and, per baseline ID, whether that baseline
// offered the same load.
type BaselineWorkloadQualification struct {
	Current   rca.WorkloadKey                      `json:"current"`
	Baselines map[string]rca.WorkloadQualification `json:"baselines"`
}

// frozenWorkloadKey records the offered workload from the compiled groups at
// run start. scripts holds each group's disclosure-safe script digest.
func frozenWorkloadKey(p *RunArchiveProvenance, test *ManagedTest, scripts map[string]string) *rca.WorkloadKey {
	compiled := map[string]*dsl.Script{}
	for _, g := range test.Groups {
		if g.script != nil {
			compiled[g.Name] = g.script
		}
	}
	key := &rca.WorkloadKey{Version: rca.WorkloadKeyVersion, Source: rca.WorkloadKeyFrozen, Groups: map[string]rca.WorkloadGroup{}, RuntimeDigest: workloadRuntimeDigest(p, nil)}
	for _, g := range p.Groups {
		group := workloadGroup(g, compiled[g.Name], p.RuntimeSettings)
		group.ScriptDigest = scripts[g.Name]
		key.Groups[g.Name] = group
	}
	return key
}

// comparisonWorkloadKey reads the frozen key from the run's initial
// provenance, or derives what the recorded provenance supports for runs
// archived before keys were frozen. Groups take their comparison names.
func comparisonWorkloadKey(r *baselineComparisonRun, mappings map[string]string, population string) rca.WorkloadKey {
	provenance := r.manifest.Provenance
	if r.manifest.InitialProvenance != nil {
		provenance = *r.manifest.InitialProvenance
	}
	comparisonName := func(name string) string {
		if mapped := mappings[r.identity.ID+"/"+name]; mapped != "" {
			return mapped
		}
		return name
	}
	var key rca.WorkloadKey
	if provenance.Workload != nil && provenance.Workload.Recorded() {
		key = *provenance.Workload
	} else {
		key = rca.WorkloadKey{Version: rca.WorkloadKeyVersion, Source: rca.WorkloadKeyDerived, Groups: map[string]rca.WorkloadGroup{}}
		for _, g := range provenance.Groups {
			key.Groups[g.Name] = workloadGroup(g, nil, provenance.RuntimeSettings)
		}
	}
	named := make(map[string]rca.WorkloadGroup, len(key.Groups))
	for name, group := range key.Groups {
		group.Levels = append([]float64(nil), group.Levels...)
		named[comparisonName(name)] = group
	}
	key.Groups = named
	// The runtime digest is keyed by group name, so it is taken under the
	// comparison names; a renamed group with the same settings then matches.
	// An older archive holds a device that its rows name as it was written, so
	// the rows are digested as they are shown now.
	rows := RunArchiveProvenance{
		RuntimeSettings: maskRuntimeSettingsOn(provenance.RuntimeSettings, runDeviceProvider(provenance.Groups)),
		Groups:          maskTestGroupsRuntimeSettings(provenance.Groups),
	}
	key.RuntimeDigest = workloadRuntimeDigest(&rows, comparisonName)
	key.Population = population
	return key
}

// workloadGroup describes one group's planned load. Without the compiled
// script the arrival model is known only when runtime overrides decide it:
// the scenario row (root) with the group's row laid over it, each read by
// what it applies (a partial row only its listed paths, a v1 row its
// sections whole).
func workloadGroup(g TestGroup, script *dsl.Script, root *RuntimeSettingsOverride) rca.WorkloadGroup {
	var pacing dsl.PacingConfig
	var think dsl.ThinkTimeConfig
	model := rca.ArrivalUnknown
	if script != nil {
		pacing, think = script.Config.Pacing, script.Config.ThinkTime
		model = rca.ArrivalClosed
		if engine.IsOpenWorkload(script) {
			model = rca.ArrivalOpen
		}
	} else if effective := mergeRuntimeSettings(root, g.RuntimeSettings); effective != nil {
		probe := &dsl.Script{}
		if err := applyRuntimeOverridesLayer(probe, effective); err == nil {
			pacing, think = probe.Config.Pacing, probe.Config.ThinkTime
			workloadModel := probe.Config.RunLogic.WorkloadModel
			if workloadModel != "" && runtimeOverrideTouchesSection(effective, "pacing") && runtimeOverrideCoversPath(effective, "run_logic.workload_model") {
				model = rca.ArrivalClosed
				if dsl.CanonicalWorkloadModel(workloadModel) == "open" && dsl.CanonicalPacingType(pacing.Type) == "tps" && pacing.TPS > 0 {
					model = rca.ArrivalOpen
				}
			}
		}
	}
	group := rca.WorkloadGroup{ArrivalModel: model, Unit: rca.LoadUnitVUsers, Levels: []float64{}}
	appendLevel := func(level float64) {
		if level > 0 && (len(group.Levels) == 0 || group.Levels[len(group.Levels)-1] != level) {
			group.Levels = append(group.Levels, level)
		}
	}
	rateStages := false
	for _, stage := range g.Stages {
		rateStages = rateStages || stage.TargetTPS != nil
	}
	switch {
	case model == rca.ArrivalOpen:
		// The open model's arrival rate is its offered load; pacing carries only
		// the remaining policy.
		group.Unit = rca.LoadUnitTPS
		if len(pacing.RateStages) > 0 {
			for i, st := range pacing.RateStages {
				if st.Warmup {
					continue
				}
				// A long ramp compiles to pieces along one line; the points
				// where they join are not levels.
				if i == 0 || !rateStageContinuesRamp(pacing.RateStages[i-1], st) {
					appendLevel(st.TargetTPS)
				}
				if st.EndTPS != nil && (i+1 == len(pacing.RateStages) || !rateStageContinuesRamp(st, pacing.RateStages[i+1])) {
					appendLevel(*st.EndTPS)
				}
			}
			pacing.RateStages = nil
		} else if rateStages {
			for _, stage := range g.Stages {
				if !stage.Warmup && stage.TargetTPS != nil {
					appendLevel(*stage.TargetTPS)
				}
			}
		} else {
			appendLevel(pacing.TPS)
		}
		pacing.TPS = 0
	case rateStages:
		// Goal-oriented stages offer a target rate that the controller meets by
		// adjusting VUsers.
		group.Unit = rca.LoadUnitTPS
		for _, stage := range g.Stages {
			if stage.TargetTPS != nil {
				appendLevel(*stage.TargetTPS)
			}
		}
	case len(g.Stages) > 0:
		for _, stage := range g.Stages {
			appendLevel(float64(stage.TargetVUsers))
		}
	default:
		appendLevel(float64(g.VUsers))
	}
	group.Pacing = workloadPacingPolicy(pacing, think)
	return group
}

// workloadPacingPolicy is a canonical, comparable description of pacing and
// think time.
func workloadPacingPolicy(pacing dsl.PacingConfig, think dsl.ThinkTimeConfig) string {
	pacing.Type = dsl.CanonicalPacingType(pacing.Type)
	think.Type = strings.ToLower(strings.TrimSpace(think.Type))
	if think.Multiplier == 0 {
		think.Multiplier = 1
	}
	encoded, err := json.Marshal(struct {
		Pacing    dsl.PacingConfig    `json:"pacing"`
		ThinkTime dsl.ThinkTimeConfig `json:"think_time"`
	}{pacing, think})
	if err != nil {
		return ""
	}
	return string(encoded)
}

// workloadRuntimeDigest covers the scenario and group runtime overrides other
// than pacing and think time, which each group key compares on its own. name
// maps each group to the name it is compared under; nil keeps its own. Each
// row is digested by what it applies (workloadRuntimeProjection), so rows
// that differ only in how they are written digest alike.
func workloadRuntimeDigest(p *RunArchiveProvenance, name func(string) string) string {
	groups := map[string]any{}
	for _, g := range p.Groups {
		key := g.Name
		if name != nil {
			key = name(g.Name)
		}
		groups[key] = workloadRuntimeProjection(g.RuntimeSettings)
	}
	return comparisonDigest(struct {
		Scenario any
		Groups   map[string]any
	}{workloadRuntimeProjection(p.RuntimeSettings), groups})
}

// workloadRuntimeOverride is the comparable form of one override row: the
// sorted paths it applies other than pacing and think time, and the
// configuration those paths produce. A v1 whole-section path stays distinct
// from a leaf path, since the two apply differently.
type workloadRuntimeOverride struct {
	Fields         []string               `json:"fields"`
	Config         dsl.ScriptConfig       `json:"config"`
	Env            map[string]string      `json:"env,omitempty"`
	RedactionRules []engine.RedactionRule `json:"redaction_rules,omitempty"`
}

// workloadRuntimeProjection returns the comparable form of row, or nil when
// row applies nothing beyond pacing and think time. Path order, a v1 row
// against the partial row listing the same paths, and pacing or think-time
// paths do not change it. A row that no longer applies is compared as
// stored, minus pacing and think time.
func workloadRuntimeProjection(row *RuntimeSettingsOverride) any {
	row = runtimeSettingsWithoutDeviceApp(row)
	if row == nil {
		return nil
	}
	fields := make([]string, 0, len(row.OverrideFields))
	for _, path := range resolveEffectiveOverrideFields(row) {
		if top := overrideFieldTopSection(path); top == "pacing" || top == "think_time" {
			continue
		}
		fields = append(fields, path)
	}
	if len(fields) == 0 {
		return nil
	}
	slices.Sort(fields)
	fields = slices.Compact(fields)
	probe := &dsl.Script{}
	if err := applyRuntimeOverridesLayer(probe, row); err != nil {
		stored := *row
		stored.Pacing, stored.ThinkTime = nil, nil
		return &stored
	}
	probe.Config.Pacing, probe.Config.ThinkTime = dsl.PacingConfig{}, dsl.ThinkTimeConfig{}
	out := workloadRuntimeOverride{Fields: fields, Config: probe.Config}
	for _, path := range fields {
		switch {
		case path == "env":
			out.Env = row.Env
		case strings.HasPrefix(path, "env."):
			if out.Env == nil {
				out.Env = map[string]string{}
			}
			key := strings.TrimPrefix(path, "env.")
			out.Env[key] = row.Env[key]
		case path == "redaction_rules":
			out.RedactionRules = row.RedactionRules
		}
	}
	return out
}

// runtimeOverrideTouchesSection reports whether o applies any path in
// section: a v1 row when it carries the section, a partial row when it lists
// the section or a path in it.
func runtimeOverrideTouchesSection(o *RuntimeSettingsOverride, section string) bool {
	for _, path := range resolveEffectiveOverrideFields(o) {
		if overrideFieldTopSection(path) == section {
			return true
		}
	}
	return false
}

// runtimeOverrideCoversPath reports whether o applies canonicalPath, by
// itself or through a section or ancestor it applies.
func runtimeOverrideCoversPath(o *RuntimeSettingsOverride, canonicalPath string) bool {
	for _, path := range resolveEffectiveOverrideFields(o) {
		if runtimeOverridePathCovers(path, canonicalPath) {
			return true
		}
	}
	return false
}

// achievedComparisonTPS is the run's time-weighted successful transaction rate
// while VUsers were active. It is reported as an outcome, never a qualifier.
func achievedComparisonTPS(summaries []IntervalSummaryRecord, started time.Time) float64 {
	total, seconds := 0.0, 0.0
	for i, summary := range summaries {
		duration, _ := loadComparisonIntervalSeconds(summaries, i, started)
		if duration <= 0 || summary.ActiveVUsers <= 0 || !finiteFloat(summary.TPS) {
			continue
		}
		total += summary.TPS * duration
		seconds += duration
	}
	if seconds == 0 {
		return 0
	}
	return total / seconds
}

// rateStageContinuesRamp reports a ramp piece that carries on the previous
// one's ramp at the same slope.
func rateStageContinuesRamp(prev, next dsl.PacingRateStage) bool {
	if prev.EndTPS == nil || next.EndTPS == nil || prev.Warmup != next.Warmup || prev.DurationSeconds <= 0 || next.DurationSeconds <= 0 {
		return false
	}
	if math.Abs(next.TargetTPS-*prev.EndTPS) > 1e-9*max(1, math.Abs(next.TargetTPS)) {
		return false
	}
	prevSlope := (*prev.EndTPS - prev.TargetTPS) / float64(prev.DurationSeconds)
	nextSlope := (*next.EndTPS - next.TargetTPS) / float64(next.DurationSeconds)
	return math.Abs(prevSlope-nextSlope) <= 1e-9*max(1, math.Abs(prevSlope))
}
