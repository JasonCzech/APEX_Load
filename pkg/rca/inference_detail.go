package rca

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// inferenceSignatures are those a request's prefill and decode time describe.
var inferenceSignatures = []string{signatures.KVCacheSaturation.Name, signatures.GPUComputeSaturation.Name, signatures.InferenceQueueing.Name}

// inferenceHalves are the parts of an inference request a series can time, by
// the word its metric's name has for them.
var inferenceHalves = []string{"prefill", "decode"}

// inferenceHalf is the part of a request a series times, "" when its name does
// not say.
func inferenceHalf(s Series) string {
	name := strings.ToLower(s.ID)
	if s.Measured != nil {
		name = strings.ToLower(s.Measured.Metric)
	}
	said := ""
	for _, half := range inferenceHalves {
		if strings.Contains(name, half) {
			if said != "" {
				return ""
			}
			said = half
		}
	}
	return said
}

// inferenceDetail is what the detail series around one symptom did.
type inferenceDetail struct {
	series  []Series
	changes map[string][]Anomaly
	symptom Anomaly
	from    time.Time
	// about says whether a series measures something behind the symptom.
	about func(Series) bool
	// own says whether it is of what the hypothesis is about, and of names what it
	// is of.
	own func(Series) bool
	of  func(Series) string
	// flat says whether a series was judged through the window and did not move.
	flat func(Series) bool
}

// cite adds to a hypothesis about an inference server which half of the slow
// requests grew, and to one about GPU compute how hot the GPU ran and what
// power it drew. They describe the cause and are none, so neither changes the
// score or the confidence.
func (d inferenceDetail) cite(h *Hypothesis) {
	if !slices.Contains(inferenceSignatures, h.Signature) {
		return
	}
	// Another server the symptom also calls is not this one. How long the requests of
	// one took says something of the hypothesis when it is about that one, or when
	// there is no other.
	alone := map[string]bool{}
	owned := false
	for _, s := range d.series {
		if measures(s) == signatures.KindInferencePhaseTime && d.about(s) {
			alone[d.of(s)] = true
			owned = owned || d.own(s)
		}
	}
	flat := map[string]bool{}
	type rise struct{ half, text string }
	var rises []rise
	for _, s := range d.series {
		kind := measures(s)
		if kind != signatures.KindInferencePhaseTime && (kind != signatures.KindGPUThermal || h.Signature != signatures.GPUComputeSaturation.Name) || !d.about(s) {
			continue
		}
		half := ""
		if kind == signatures.KindInferencePhaseTime {
			if !d.own(s) && (owned || len(alone) > 1) {
				continue
			}
			if half = inferenceHalf(s); half == "" {
				continue
			}
		}
		at := slices.IndexFunc(d.changes[s.ID], func(a Anomaly) bool {
			return a.Scope == d.symptom.Scope && a.Direction == DirectionIncrease && a.Pattern == "" && !a.Onset.Before(d.from) && !a.Onset.After(d.symptom.End)
		})
		if at < 0 {
			if half != "" {
				was, seen := flat[half]
				flat[half] = d.flat(s) && (was || !seen)
			}
			continue
		}
		a := d.changes[s.ID][at]
		h.Supporting = append(h.Supporting, a.Evidence...)
		rises = append(rises, rise{half, s.ID + " rose" + fromTo(a)})
	}
	grew := map[string]bool{}
	for _, r := range rises {
		grew[r.half] = true
	}
	for _, r := range rises {
		if r.half == "" {
			h.ConfidenceReasons = append(h.ConfidenceReasons, r.text+": it describes how hard the GPU worked, and is no cause by itself")
			continue
		}
		said := r.text + ": the " + r.half + " half of the slow requests grew"
		for _, other := range inferenceHalves {
			if other != r.half && !grew[other] && flat[other] {
				said += ", and the " + other + " half did not"
			}
		}
		h.ConfidenceReasons = append(h.ConfidenceReasons, said)
	}
}

// fromTo is what a change went from and to, "" when it does not say.
func fromTo(a Anomaly) string {
	if a.ReferenceMedian == nil || a.ObservedMedian == nil {
		return ""
	}
	number := func(v float64) string { return strconv.FormatFloat(v, 'g', 3, 64) }
	return strings.TrimRight(fmt.Sprintf(" from %s to %s %s", number(*a.ReferenceMedian), number(*a.ObservedMedian), a.Unit), " ")
}
