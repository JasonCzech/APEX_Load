package rca

import (
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Bounds on what the run's protocols other than plain HTTP recorded of their
// dependencies.
const (
	// MaxBrowserHosts are the hosts pages loaded resources from whose series
	// are judged, and MaxBrowserHostCandidates those counted first.
	MaxBrowserHosts          = 64
	MaxBrowserHostCandidates = 1024
	// MaxBrowserRowEntries are the network entries read of one browser action.
	MaxBrowserRowEntries = 200
	// MaxBrowserSymptomActions are the actions a page metric read as a symptom
	// is attached to.
	MaxBrowserSymptomActions = 100
)

// DependencyBrowser is the dependency type of a host pages loaded resources
// from.
const DependencyBrowser = "browser"

// LimitationBrowserSymptomsUnused: page metrics were asked for as symptoms, but
// the run's transactions could be judged themselves, or it has none to read.
const LimitationBrowserSymptomsUnused = "browser_symptoms_unused"

// browserSymptomMetrics are the page metrics that say how long a user waited.
var browserSymptomMetrics = []string{"lcp", "inp"}

// browserSymptoms reads the run's page metrics as latency symptoms when it was
// asked to and no transaction or action has enough values at one load to judge.
// They stay advisory otherwise.
func browserSymptoms(input DetectionInput, params DetectParams) ([]Series, []Limitation) {
	unused := func(why string) ([]Series, []Limitation) {
		return input.Series, []Limitation{{Code: LimitationBrowserSymptomsUnused, Detail: "page metrics were not read as symptoms: " + why}}
	}
	levels := sortedLevels(input.Levels)
	for _, s := range input.Series {
		if s.role() == RoleSymptom && s.judgeable(levels, params) {
			return unused("the run's own transactions can be judged")
		}
	}
	out := slices.Clone(input.Series)
	found := false
	for i, s := range out {
		if s.Kind == SeriesBrowserDocument && slices.ContainsFunc(browserSymptomMetrics, func(metric string) bool { return strings.HasPrefix(s.ID, SeriesBrowserDocument+"/"+metric+"/") }) {
			out[i].Role, out[i].Measures, found = RoleSymptom, signatures.KindLatency, true
		}
	}
	if !found {
		return unused("the run archived no LCP or INP")
	}
	return out, nil
}

// judgeable reports whether a series has a baseline and a confirmed onset's
// worth of values at some load.
func (s Series) judgeable(levels []LoadLevel, params DetectParams) bool {
	for _, group := range levelGroups(levels, params.LevelTolerance) {
		at, usable := s.over(levels[group[0]]), 0
		for _, p := range s.Points {
			if usableForSeries(s, p) && slices.ContainsFunc(group, func(i int) bool { return at.within(p, levels[i]) }) {
				usable++
			}
		}
		if usable >= params.minBaseline(at)+params.ConfirmBuckets {
			return true
		}
	}
	return false
}
