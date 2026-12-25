package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Latency distribution bounds: what one response may hold, whatever the run.
const (
	latencyDistributionMaxBins        = 60
	latencyDistributionMaxTimeColumns = 120
	latencyDistributionMaxLatencyRows = 40
	// latencyDistributionMaxSeries caps per-transaction series returned on a histogram,
	// folding any tail items into an "Other" series so bin totals reconcile exactly.
	latencyDistributionMaxSeries = 12
	// latencyDistributionMaxNames bounds the distinct transaction and request
	// names one request tracks while it chooses what to merge.
	latencyDistributionMaxNames = 10_000
	latencyDistributionMaxQuery = 512
	// latencyDistributionFloorMs is the lowest bin edge: a log scale cannot
	// start at zero.
	latencyDistributionFloorMs = 0.001

	// Qualities: merged duration sketches, merged t-digests (intervals
	// recorded before the sketch), distributions rebuilt from archived rows,
	// or the four scalar percentiles alone.
	latencyQualitySketch = "sketch"
	latencyQualityDigest = "digest"
	latencyQualityRows   = "rows"
	latencyQualityScalar = "scalar"

	// Populations the route accepts. "script" is the transaction population
	// without its automatic per-request rows; "request" is an alias of
	// "action".
	latencyPopulationTransaction = "transaction"
	latencyPopulationScript      = "script"
	latencyPopulationAction      = "action"
	latencyPopulationRequest     = "request"
)

// latencyOverflowKey is the key under which the engine folds names past its
// per-interval bound.
const latencyOverflowKey = "__other__"

// latencyDistributionQuantiles are the fixed percentiles of the curve.
var latencyDistributionQuantiles = []float64{1, 5, 10, 25, 50, 75, 90, 95, 99, 99.9}

// ArchiveLatencyDistribution is one scope's latency distribution over a time
// window: a histogram, a percentile curve and a time × latency heatmap, all in
// milliseconds. Histogram and heatmap are omitted when only scalar
// percentiles were recorded.
type ArchiveLatencyDistribution struct {
	Population string     `json:"population"`
	Name       string     `json:"name,omitempty"`
	Group      string     `json:"group,omitempty"`
	From       *time.Time `json:"from,omitempty"`
	To         *time.Time `json:"to,omitempty"`
	// Count and Errors are the attempts the distribution describes. NotTimed
	// of them had no response time (device steps whose screen was already
	// there): they are in no bin, percentile or heatmap cell.
	Count    int64 `json:"count"`
	Errors   int64 `json:"errors"`
	NotTimed int64 `json:"not_timed,omitempty"`
	// OverSlaCount is populated when the caller specifies sla_ms > 0: the number
	// of samples whose merged distribution duration exceeds sla_ms.
	OverSlaCount *int64 `json:"over_sla_count,omitempty"`
	// Intervals is how many archived intervals contributed; for a group,
	// which is read from the archived rows, how many time columns did.
	Intervals int `json:"intervals"`
	// Quality is "sketch", "digest", "rows" or "scalar". Incomplete is set
	// when a source interval was incomplete, the archived file was truncated,
	// or a contributing interval kept only scalar percentiles beside mergeable
	// ones (those are left out of the histogram and heatmap).
	Quality         string                   `json:"quality"`
	Incomplete      bool                     `json:"incomplete,omitempty"`
	Histogram       *LatencyHistogram        `json:"histogram,omitempty"`
	PercentileCurve []LatencyPercentilePoint `json:"percentile_curve"`
	Heatmap         *LatencyHeatmap          `json:"heatmap,omitempty"`
	// UnavailableReason says why the script population could not be told
	// apart from its automatic per-request rows; the distribution is then
	// empty, as the report omits script-only totals when origins are unknown.
	UnavailableReason string `json:"unavailable_reason,omitempty"`
	// ExpectedCount is the scope's attempts in the run report, for a request
	// without a time window; CoveragePct is Count as a share of it. The
	// interval distributions are copied from the stored intervals, so an
	// interval whose evidence was never stored (a lost telemetry window) is
	// missing from them: the distribution is then marked incomplete.
	ExpectedCount *int64   `json:"expected_count,omitempty"`
	CoveragePct   *float64 `json:"coverage_pct,omitempty"`
}

// LatencyHistogram has len(EdgesMs) == len(Counts)+1 log-spaced edges.
type LatencyHistogram struct {
	EdgesMs []float64                `json:"edges_ms"`
	Counts  []int64                  `json:"counts"`
	Series  []LatencyHistogramSeries `json:"series,omitempty"`
}

// LatencyHistogramSeries breaks down one transaction or action across the
// parent LatencyHistogram's bins so each bin's series counts sum to Counts[b].
type LatencyHistogramSeries struct {
	Name         string   `json:"name"`
	Group        string   `json:"group,omitempty"`
	IsOther      bool     `json:"is_other,omitempty"`
	Count        int64    `json:"count"`
	Errors       int64    `json:"errors,omitempty"`
	NotTimed     int64    `json:"not_timed,omitempty"` // in Count, not in Counts
	OverSlaCount *int64   `json:"over_sla_count,omitempty"`
	P50Ms        *float64 `json:"p50_ms,omitempty"`
	P95Ms        *float64 `json:"p95_ms,omitempty"`
	P99Ms        *float64 `json:"p99_ms,omitempty"`
	Counts       []int64  `json:"counts"`
}

// LatencyPercentilePoint is one percentile (P, 0-100) of the window.
type LatencyPercentilePoint struct {
	P  float64 `json:"p"`
	Ms float64 `json:"ms"`
}

// LatencyHeatmap counts samples per time column and latency row:
// Counts[column][row], with len(TimeEdges) == columns+1 and
// len(LatencyEdgesMs) == rows+1 (log-spaced).
type LatencyHeatmap struct {
	TimeEdges      []time.Time `json:"time_edges"`
	LatencyEdgesMs []float64   `json:"latency_edges_ms"`
	Counts         [][]int64   `json:"counts"`
}

// latencyDistributionQuery is the parsed request.
type latencyDistributionQuery struct {
	population string // transaction, script or action
	name       string
	names      []string
	nameSet    map[string]struct{}
	group      string
	from, to   time.Time
	scope      archiveIntervalScope
	matcher    *archiveIntervalMatcher
	bins       int
	slaMs      float64
}

func (q latencyDistributionQuery) inWindow(at time.Time) bool {
	if !((q.from.IsZero() || !at.Before(q.from)) && (q.to.IsZero() || !at.After(q.to))) {
		return false
	}
	if q.matcher != nil && !q.matcher.matchesTimestamp(at) {
		return false
	}
	return true
}

func (q latencyDistributionQuery) selectedNames() []string {
	if len(q.names) > 0 {
		return q.names
	}
	if q.name != "" {
		return []string{q.name}
	}
	return nil
}

func (q latencyDistributionQuery) matchesName(name string) bool {
	if len(q.nameSet) > 0 {
		_, ok := q.nameSet[name]
		return ok
	}
	if len(q.names) > 0 {
		for _, candidate := range q.names {
			if candidate == name {
				return true
			}
		}
		return false
	}
	return q.name == "" || q.name == name
}

// handleGetRunArchiveLatencyDistribution serves the archived interval
// distributions of one population (and optionally one or more names, group,
// active VUsers bounds and time window) at a size a page can draw.
func (s *Server) handleGetRunArchiveLatencyDistribution(w http.ResponseWriter, r *http.Request) {
	record, lease, ok := s.requireRunArchive(w, r)
	if !ok {
		return
	}
	defer lease.Release()
	query, message := parseLatencyDistributionQuery(r)
	if message != "" {
		writeError(w, http.StatusBadRequest, message)
		return
	}
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read archive manifest")
		return
	}
	if strings.TrimSpace(manifest.IntervalDistributionsFile) == "" {
		writeError(w, http.StatusNotFound, "latency distributions were not captured for this run")
		return
	}
	if query.scope.active() {
		matcher, err := buildArchiveIntervalMatcher(record, query.scope)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read archive interval summaries: "+err.Error())
			return
		}
		query.matcher = matcher
	}
	out, err := buildArchiveLatencyDistribution(r.Context(), record, manifest, query)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read archive latency distributions: "+err.Error())
		return
	}
	// The run report, once cached (the page requests it first), holds the
	// exact count of every scope and single-group ownership of transactions.
	cachedReport := s.archiveReadCaches().reports.peek(runArchiveReportCacheKey(record))
	if query.from.IsZero() && query.to.IsZero() && !query.scope.hasVUsersFilter() && out.UnavailableReason == "" {
		applyLatencyCoverage(out, cachedReport, query)
	}
	applyLatencySeriesGroups(out, cachedReport, query)
	writeJSON(w, http.StatusOK, out)
}

func applyLatencySeriesGroups(out *ArchiveLatencyDistribution, report *RunArchiveReport, query latencyDistributionQuery) {
	if out == nil || out.Histogram == nil || len(out.Histogram.Series) == 0 || report == nil || query.group != "" {
		return
	}
	pop := latencyPopulationTransaction
	if query.population == latencyPopulationAction {
		pop = latencyPopulationAction
	}
	breakdown := report.GroupBreakdown[pop]
	if len(breakdown) == 0 {
		return
	}
	for i := range out.Histogram.Series {
		s := &out.Histogram.Series[i]
		if s.IsOther || s.Name == "" {
			continue
		}
		owner := ""
		seen := false
		multi := false
		for gName, gb := range breakdown {
			if item, ok := gb.Items[s.Name]; ok && item.Transactions > 0 {
				if !seen {
					owner = gName
					seen = true
				} else if owner != gName {
					multi = true
					break
				}
			}
		}
		if !multi && owner != "" {
			s.Group = owner
		}
	}
}

// applyLatencyCoverage compares the distribution's count with the report's
// count for the same scope (read only; the report is shared by the cache).
func applyLatencyCoverage(out *ArchiveLatencyDistribution, report *RunArchiveReport, query latencyDistributionQuery) {
	if out == nil || report == nil {
		return
	}
	var expected int64
	known := false
	population := latencyPopulationTransaction
	if query.population == latencyPopulationAction {
		population = latencyPopulationAction
	}
	selectedNames := query.selectedNames()
	switch {
	case query.group != "":
		breakdown, ok := report.GroupBreakdown[population][query.group]
		if !ok || query.population == latencyPopulationScript && len(selectedNames) == 0 {
			break
		}
		if len(selectedNames) == 0 {
			expected, known = breakdown.Totals.Transactions, true
		} else {
			for _, name := range selectedNames {
				if item, ok := breakdown.Items[name]; ok {
					expected += item.Transactions
					known = true
				}
			}
		}
	case len(selectedNames) > 0:
		rows := report.ByTransaction
		if population == latencyPopulationAction {
			rows = report.ByRequest
		}
		for _, name := range selectedNames {
			if row, ok := rows[name]; ok && (query.population != latencyPopulationScript || row.Origin != archiveTransactionOriginAutoRequest) {
				expected += row.Transactions
				known = true
			}
		}
	default:
		metrics, ok := report.MetricPopulations[population]
		switch {
		case !ok:
		case query.population == latencyPopulationScript:
			if metrics.ScriptOnly != nil {
				expected, known = metrics.ScriptOnly.Transactions, true
			}
		default:
			expected, known = metrics.Transactions, true
		}
	}
	if !known || expected <= 0 {
		return
	}
	pct := math.Round(float64(out.Count)/float64(expected)*1000) / 10
	out.ExpectedCount, out.CoveragePct = &expected, &pct
	if out.Count < expected {
		out.Incomplete = true
	}
}

func parseArchiveScopedNames(rawNames []string) (map[string]struct{}, []string, string) {
	if len(rawNames) == 0 {
		return nil, nil, ""
	}
	nameSet := make(map[string]struct{}, len(rawNames))
	names := make([]string, 0, len(rawNames))
	for _, raw := range rawNames {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > latencyDistributionMaxQuery {
			return nil, nil, "name and group must be at most 512 bytes"
		}
		if _, exists := nameSet[trimmed]; exists {
			continue
		}
		if len(nameSet) >= maxScopeExactNames {
			return nil, nil, fmt.Sprintf("name must contain at most %d names", maxScopeExactNames)
		}
		nameSet[trimmed] = struct{}{}
		names = append(names, trimmed)
	}
	if len(nameSet) == 0 {
		return nil, nil, ""
	}
	return nameSet, names, ""
}

func parseLatencyDistributionQuery(r *http.Request) (latencyDistributionQuery, string) {
	values := r.URL.Query()
	query := latencyDistributionQuery{bins: latencyDistributionMaxBins}
	switch population := strings.TrimSpace(values.Get("population")); population {
	case "", latencyPopulationTransaction:
		query.population = latencyPopulationTransaction
	case latencyPopulationScript:
		query.population = latencyPopulationScript
	case latencyPopulationAction, latencyPopulationRequest:
		query.population = latencyPopulationAction
	default:
		return query, "invalid population: want transaction, script, action or request"
	}
	query.group = strings.TrimSpace(values.Get("group"))
	if len(query.group) > latencyDistributionMaxQuery {
		return query, "name and group must be at most 512 bytes"
	}
	if rawNames := values["name"]; len(rawNames) > 0 {
		nameSet, names, nameErr := parseArchiveScopedNames(rawNames)
		if nameErr != "" {
			return query, nameErr
		}
		query.nameSet = nameSet
		query.names = names
		if len(query.names) > 0 {
			query.name = query.names[0]
		}
	}
	scope, scopeErr := parseArchiveIntervalScopeQuery(values)
	if scopeErr != "" {
		return query, scopeErr
	}
	query.scope = scope
	query.from = scope.from
	query.to = scope.to
	if raw := strings.TrimSpace(values.Get("buckets")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > latencyDistributionMaxBins {
			return query, "invalid buckets: want 1 to 60"
		}
		query.bins = parsed
	}
	if raw := strings.TrimSpace(values.Get("sla_ms")); raw != "" {
		parsed, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed <= 0 {
			return query, "invalid sla_ms: want positive finite milliseconds"
		}
		query.slaMs = parsed
	}
	return query, ""
}

// latencyDistributionLine decodes one interval_distributions.jsonl record,
// keeping its dimensions raw so only the one the query reads is decoded.
type latencyDistributionLine struct {
	Timestamp     time.Time                  `json:"timestamp"`
	WindowSeconds float64                    `json:"window_seconds"`
	Source        string                     `json:"source"`
	Incomplete    bool                       `json:"incomplete,omitempty"`
	Dimensions    map[string]json.RawMessage `json:"dimensions"`
}

// latencyKeyFacts is what the first pass learns about one name.
type latencyKeyFacts struct {
	mergeable, sketch, digest, scalar, rows int
	sketchSamples, digestSamples            int64
}

var errLatencyDistributionNames = errors.New("archive latency distributions exceed the name limit")

// buildArchiveLatencyDistribution streams the archived distributions twice:
// once to learn which names, qualities and time span the window holds, and
// once to merge them. Memory follows the response bounds, not the archive.
// A group filter reads the archived transaction rows instead, because the
// interval distributions are not kept per group.
func buildArchiveLatencyDistribution(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest, query latencyDistributionQuery) (*ArchiveLatencyDistribution, error) {
	out := &ArchiveLatencyDistribution{Population: query.population, Name: query.name, Group: query.group, PercentileCurve: []LatencyPercentilePoint{}, Incomplete: manifest.IntervalDistributionsTruncated}
	if !query.from.IsZero() {
		from := query.from
		out.From = &from
	}
	if !query.to.IsZero() {
		to := query.to
		out.To = &to
	}
	selector := func(m *RunArchiveManifest) string { return m.IntervalDistributionsFile }
	dimension := latencyPopulationTransaction
	if query.population == latencyPopulationAction {
		dimension = latencyPopulationAction
	}

	// Pass 1: request names (to tell automatic rows from script ones), the
	// facts of every name in the window, and the window's time span.
	requestNames := map[string]struct{}{}
	// requestsCapped: an interval's request names were cut at the key bound
	// (folded into __other__, or a rebuild kept exactly the first
	// intervalDistributionMaxKeys). rowsTruncated: a rebuild stopped at its
	// observation bound, so later request rows of the interval were not read.
	requestsCapped, rowsTruncated := false, false
	facts := map[string]*latencyKeyFacts{}
	var first, last time.Time
	// Recorded windows, rounded to 10 ms, by count: the most common one sizes
	// the heatmap columns, so a short first or last window cannot.
	windows := map[time.Duration]int{}
	windowRecords := 0
	err := forEachArchiveRecordContext(ctx, record, selector, func(line *latencyDistributionLine) error {
		if query.population == latencyPopulationScript {
			var actions map[string]json.RawMessage
			if raw := line.Dimensions[latencyPopulationAction]; len(raw) > 0 {
				if err := json.Unmarshal(raw, &actions); err != nil {
					return err
				}
			}
			// Whether this interval's request names are all there matters
			// only inside the window: the engine folds names past its bound
			// into __other__, and a rebuild from rows keeps only the first
			// intervalDistributionMaxKeys names and marks the interval
			// incomplete. A native interval is marked incomplete for other
			// reasons (lost telemetry), which do not cut its names.
			if query.inWindow(line.Timestamp.UTC()) {
				_, folded := actions[latencyOverflowKey]
				if folded || len(actions) >= intervalDistributionMaxKeys {
					requestsCapped = true
				} else if line.Source == intervalDistributionSourceRows && line.Incomplete && len(actions) > 0 {
					rowsTruncated = true
				}
			}
			for name := range actions {
				if name == latencyOverflowKey {
					continue
				}
				if _, ok := requestNames[name]; !ok {
					if len(requestNames) >= latencyDistributionMaxNames {
						return errLatencyDistributionNames
					}
					requestNames[name] = struct{}{}
				}
			}
		}
		at := line.Timestamp.UTC()
		if !query.inWindow(at) {
			return nil
		}
		windowRecords++
		if first.IsZero() || at.Before(first) {
			first = at
		}
		if at.After(last) {
			last = at
		}
		if recorded := time.Duration(line.WindowSeconds * float64(time.Second)).Round(10 * time.Millisecond); recorded > 0 && len(windows) < latencyDistributionMaxNames {
			windows[recorded]++
		}
		if query.group != "" {
			return nil
		}
		metrics, err := decodeLatencyDimension(line, dimension)
		if err != nil {
			return err
		}
		for name, metric := range metrics {
			if !query.matchesName(name) || metric.Count <= 0 {
				continue
			}
			if noResponseTime(metric.Count, metric.NotTimed) {
				continue // no distribution to choose a form for
			}
			f := facts[name]
			if f == nil {
				if len(facts) >= latencyDistributionMaxNames {
					return errLatencyDistributionNames
				}
				f = &latencyKeyFacts{}
				facts[name] = f
			}
			hasSketch := engine.DurationSketchForCount(metric.DurationSketch, metric.timed()) != nil
			hasDigest := engine.ValidateDurationDigest(metric.DurationDigest, metric.timed()) == nil
			switch {
			case hasSketch || hasDigest:
				f.mergeable++
				if hasSketch {
					f.sketch++
					f.sketchSamples += metric.timed()
				}
				if hasDigest {
					f.digest++
					f.digestSamples += metric.timed()
				}
				if metric.PercentileQuality == intervalPercentileRows {
					f.rows++
				}
			default:
				f.scalar++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	selected := func(name string) bool {
		if !query.matchesName(name) {
			return false
		}
		if query.population == latencyPopulationScript {
			_, automatic := requestNames[name]
			return !automatic && name != latencyOverflowKey
		}
		return true
	}
	if first.IsZero() {
		return out, nil
	}
	if query.population == latencyPopulationScript {
		// The report's rule: a transaction is automatic when a request has its
		// name. Without the full set of request names the origins are unknown.
		switch {
		// A run with no request rows has no automatic ones either: every
		// transaction is a script one, as archiveTransactionOriginsKnown has it
		// for a run without requests.
		case requestsCapped:
			out.UnavailableReason = "request names exceeded the per-interval key limit, so automatic rows cannot be told apart from script transactions"
			return out, nil
		case rowsTruncated:
			out.UnavailableReason = "the interval distributions were rebuilt from truncated rows, so request names may be missing and automatic rows cannot be told apart from script transactions"
			return out, nil
		}
	}
	var window time.Duration
	best := 0
	for recorded, count := range windows {
		if count > best || count == best && recorded < window {
			window, best = recorded, count
		}
	}
	if window <= 0 {
		// Records without a recorded window: their spacing.
		window = time.Second
		if windowRecords > 1 {
			window = max(last.Sub(first)/time.Duration(windowRecords-1), time.Millisecond)
		}
	}
	start := first.Add(-window)

	if query.group != "" {
		return out, mergeLatencyRows(ctx, record, query, selected, start, last, window, out)
	}

	var total latencyKeyFacts
	for name, f := range facts {
		if !selected(name) {
			continue
		}
		total.mergeable += f.mergeable
		total.sketch += f.sketch
		total.digest += f.digest
		total.scalar += f.scalar
		total.rows += f.rows
	}
	mode := latencyQualityScalar
	switch {
	case total.mergeable == 0:
	case total.sketch == total.mergeable:
		mode = latencyQualitySketch
	case total.digest == total.mergeable:
		mode = latencyQualityDigest
	default:
		// Some intervals kept only a sketch and others only a digest: the
		// sketches are merged and the rest left out.
		mode, out.Incomplete = latencyQualitySketch, true
	}
	if total.scalar > 0 && mode != latencyQualityScalar {
		out.Incomplete = true
	}
	out.Quality = mode
	if mode == latencyQualitySketch && total.rows == total.mergeable && total.rows > 0 {
		out.Quality = latencyQualityRows
	}

	// Build ordered per-name series accumulators (capped at latencyDistributionMaxSeries).
	var orderedSeries []*latencySeriesAcc
	var seriesByName map[string]*latencySeriesAcc
	if mode != latencyQualityScalar {
		type seriesCandidate struct {
			name    string
			samples int64
		}
		var otherAcc *latencySeriesAcc
		var overflowSamples int64
		candidateSet := make(map[string]int64, len(facts))
		for name, f := range facts {
			if !selected(name) {
				continue
			}
			var samples int64
			if mode == latencyQualityDigest {
				samples = f.digestSamples
			} else {
				samples = f.sketchSamples
			}
			if samples <= 0 {
				continue
			}
			if name == latencyOverflowKey {
				overflowSamples += samples
				continue
			}
			candidateSet[name] = samples
		}
		if overflowSamples > 0 {
			otherAcc = &latencySeriesAcc{name: "Other", isOther: true}
		}
		var orderedNames []string
		if len(query.names) > 0 {
			for _, name := range query.names {
				if candidateSet[name] > 0 {
					orderedNames = append(orderedNames, name)
				}
			}
		} else {
			cands := make([]seriesCandidate, 0, len(candidateSet))
			for name, samples := range candidateSet {
				cands = append(cands, seriesCandidate{name: name, samples: samples})
			}
			sort.Slice(cands, func(i, j int) bool {
				if cands[i].samples != cands[j].samples {
					return cands[i].samples > cands[j].samples
				}
				return cands[i].name < cands[j].name
			})
			orderedNames = make([]string, len(cands))
			for i, c := range cands {
				orderedNames[i] = c.name
			}
		}
		if len(orderedNames) > 0 || otherAcc != nil {
			seriesByName = make(map[string]*latencySeriesAcc, len(orderedNames)+1)
			limit := len(orderedNames)
			if len(orderedNames) > latencyDistributionMaxSeries || (otherAcc != nil && len(orderedNames) >= latencyDistributionMaxSeries) {
				limit = latencyDistributionMaxSeries - 1
				if otherAcc == nil {
					otherAcc = &latencySeriesAcc{name: "Other", isOther: true}
				}
			}
			for i, name := range orderedNames {
				if i < limit {
					acc := &latencySeriesAcc{name: name}
					orderedSeries = append(orderedSeries, acc)
					seriesByName[name] = acc
				} else {
					seriesByName[name] = otherAcc
				}
			}
			if otherAcc != nil {
				if overflowSamples > 0 {
					seriesByName[latencyOverflowKey] = otherAcc
				}
				orderedSeries = append(orderedSeries, otherAcc)
			}
		}
	}

	// Pass 2: merge the selected distributions, overall and per time column.
	columns := newLatencyColumns(start, last, window)
	var scalar latencyScalarAccumulator
	err = forEachArchiveRecordContext(ctx, record, selector, func(line *latencyDistributionLine) error {
		at := line.Timestamp.UTC()
		if !query.inWindow(at) {
			return nil
		}
		metrics, err := decodeLatencyDimension(line, dimension)
		if err != nil {
			return err
		}
		contributed := false
		// Merge in name order: merging t-digests depends on the order.
		names := make([]string, 0, len(metrics))
		for name := range metrics {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			metric := metrics[name]
			if metric.Count <= 0 || !selected(name) {
				continue
			}
			if noResponseTime(metric.Count, metric.NotTimed) {
				if acc := seriesByName[name]; acc != nil {
					acc.errors += metric.Errors
					acc.notTimed += metric.NotTimed
				}
			} else if mode == latencyQualityScalar {
				scalar.add(metric)
			} else if !columns.mergeMetric(columns.midpoint(at, line.WindowSeconds), metric, mode) {
				continue
			} else if acc := seriesByName[name]; acc != nil {
				acc.merge.mergeMetric(metric, mode)
				acc.count += metric.timed()
				acc.errors += metric.Errors
				acc.notTimed += metric.NotTimed
			}
			out.Count += metric.Count
			out.Errors += metric.Errors
			out.NotTimed += metric.NotTimed
			contributed = true
		}
		if contributed {
			out.Intervals++
			if line.Incomplete {
				out.Incomplete = true
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if mode == latencyQualityScalar {
		out.PercentileCurve = scalar.curve()
		if out.Count == out.NotTimed {
			out.Quality = ""
		}
		return out, nil
	}
	columns.finish(out, query.bins, orderedSeries, query.slaMs)
	return out, nil
}

func decodeLatencyDimension(line *latencyDistributionLine, dimension string) (map[string]IntervalDistributionMetric, error) {
	raw := line.Dimensions[dimension]
	if len(raw) == 0 {
		return nil, nil
	}
	var metrics map[string]IntervalDistributionMetric
	if err := json.Unmarshal(raw, &metrics); err != nil {
		return nil, err
	}
	return metrics, nil
}

// latencyMerge is one mergeable distribution: a duration sketch or a t-digest
// of nanoseconds.
type latencyMerge struct {
	sketch *engine.DurationSketch
	digest *engine.TDigest
}

func (m *latencyMerge) count() int64 {
	if m.sketch != nil {
		return m.sketch.Count()
	}
	if m.digest != nil {
		return m.digest.Count()
	}
	return 0
}

func (m *latencyMerge) quantileMs(q float64) float64 {
	if m.sketch != nil {
		return m.sketch.Quantile(q) / float64(time.Millisecond)
	}
	if m.digest != nil {
		return m.digest.Quantile(q) / float64(time.Millisecond)
	}
	return 0
}

// boundsMs returns the exact minimum and maximum.
func (m *latencyMerge) boundsMs() (float64, float64) {
	if m.sketch != nil {
		return m.sketch.Min() / float64(time.Millisecond), m.sketch.Max() / float64(time.Millisecond)
	}
	if m.digest != nil && m.digest.Count() > 0 {
		snapshot := m.digest.Snapshot()
		return snapshot.Min / float64(time.Millisecond), snapshot.Max / float64(time.Millisecond)
	}
	return 0, 0
}

// rawBinWeights spreads the distribution over log-spaced edges without rounding.
// A sketch places each bucket's count at the bucket's value; a digest places
// each centroid's weight at its mean.
func (m *latencyMerge) rawBinWeights(edges []float64) []float64 {
	bins := len(edges) - 1
	weights := make([]float64, bins)
	if m.sketch != nil && m.sketch.Count() > 0 {
		snapshot := m.sketch.Snapshot()
		weights[0] += float64(snapshot.ZeroCount)
		gamma := (1 + engine.DurationSketchRelativeAccuracy) / (1 - engine.DurationSketchRelativeAccuracy)
		for _, bin := range snapshot.Bins {
			value := 2 * math.Pow(gamma, float64(bin.Index)) / (1 + gamma)
			value = math.Min(snapshot.Max, math.Max(snapshot.Min, value))
			weights[latencyBinIndex(edges, value/float64(time.Millisecond))] += float64(bin.Count)
		}
	} else if m.digest != nil && m.digest.Count() > 0 {
		for _, centroid := range m.digest.Snapshot().Centroids {
			weights[latencyBinIndex(edges, centroid.Mean/float64(time.Millisecond))] += centroid.Weight
		}
	}
	return weights
}

// rawCountAboveMs counts samples strictly exceeding thresholdMs inside the merged distribution.
func (m *latencyMerge) rawCountAboveMs(thresholdMs float64) float64 {
	if thresholdMs <= 0 {
		return 0
	}
	thresholdNs := thresholdMs * float64(time.Millisecond)
	var over float64
	if m.sketch != nil && m.sketch.Count() > 0 {
		snapshot := m.sketch.Snapshot()
		gamma := (1 + engine.DurationSketchRelativeAccuracy) / (1 - engine.DurationSketchRelativeAccuracy)
		for _, bin := range snapshot.Bins {
			value := 2 * math.Pow(gamma, float64(bin.Index)) / (1 + gamma)
			value = math.Min(snapshot.Max, math.Max(snapshot.Min, value))
			if value > thresholdNs {
				over += float64(bin.Count)
			}
		}
		return over
	}
	if m.digest != nil && m.digest.Count() > 0 {
		for _, centroid := range m.digest.Snapshot().Centroids {
			if centroid.Mean > thresholdNs {
				over += centroid.Weight
			}
		}
	}
	return over
}

func (m *latencyMerge) countAboveMs(thresholdMs float64) int64 {
	total := m.count()
	if total <= 0 || thresholdMs <= 0 {
		return 0
	}
	rounded := int64(math.Round(m.rawCountAboveMs(thresholdMs)))
	return min(max(rounded, 0), total)
}

// binCounts rounds rawBinWeights cumulatively so the counts add up to the rounded total.
func (m *latencyMerge) binCounts(edges []float64) []int64 {
	weights := m.rawBinWeights(edges)
	counts := make([]int64, len(weights))
	var cumulative float64
	var assigned int64
	for i, weight := range weights {
		cumulative += weight
		next := int64(math.Round(cumulative))
		counts[i] = next - assigned
		assigned = next
	}
	return counts
}

func (m *latencyMerge) mergeMetric(metric IntervalDistributionMetric, mode string) bool {
	if mode == latencyQualityDigest {
		if engine.ValidateDurationDigest(metric.DurationDigest, metric.timed()) != nil {
			return false
		}
		if m.digest == nil {
			m.digest = engine.NewTDigest(intervalDistributionCompression)
		}
		m.digest.Merge(engine.NewTDigestFromSnapshot(*metric.DurationDigest))
		return true
	}
	sketch := engine.DurationSketchForCount(metric.DurationSketch, metric.timed())
	if sketch == nil {
		return false
	}
	if m.sketch == nil {
		m.sketch = engine.NewDurationSketch()
	}
	m.sketch.Merge(sketch)
	return true
}

func (m *latencyMerge) addValue(ns float64) {
	if m.sketch == nil {
		m.sketch = engine.NewDurationSketch()
	}
	m.sketch.Add(ns)
}

func (m *latencyMerge) mergeFrom(other *latencyMerge) {
	if other == nil {
		return
	}
	if other.sketch != nil && other.sketch.Count() > 0 {
		if m.sketch == nil {
			m.sketch = engine.NewDurationSketch()
		}
		m.sketch.Merge(other.sketch)
	}
	if other.digest != nil && other.digest.Count() > 0 {
		if m.digest == nil {
			m.digest = engine.NewTDigest(intervalDistributionCompression)
		}
		m.digest.Merge(other.digest)
	}
}

type latencySeriesAcc struct {
	name    string
	group   string
	isOther bool
	// count is the timed attempts, which merge holds; notTimed the others.
	count    int64
	errors   int64
	notTimed int64
	merge    latencyMerge
}

func seriesQuantiles(acc *latencySeriesAcc) (*float64, *float64, *float64) {
	if acc == nil || acc.merge.count() <= 0 {
		return nil, nil, nil
	}
	p50 := roundLatencyMs(acc.merge.quantileMs(0.50))
	p95 := roundLatencyMs(acc.merge.quantileMs(0.95))
	p99 := roundLatencyMs(acc.merge.quantileMs(0.99))
	return &p50, &p95, &p99
}

// reconcileHistogramSeriesCounts spreads each bin's integer total across active
// series using Hamilton's largest-remainder apportionment so every bin sums
// identically to totalCounts[b] (and similarly reconciles OverSlaCount when provided).
func reconcileHistogramSeriesCounts(totalCounts []int64, series []*latencySeriesAcc, edges []float64, totalOverSla *int64, slaMs float64) []LatencyHistogramSeries {
	active := make([]*latencySeriesAcc, 0, len(series))
	for _, acc := range series {
		if acc != nil && acc.count > 0 {
			active = append(active, acc)
		}
	}
	if len(active) == 0 {
		return nil
	}
	if len(active) == 1 {
		p50, p95, p99 := seriesQuantiles(active[0])
		var overPtr *int64
		if totalOverSla != nil && slaMs > 0 {
			v := min(max(*totalOverSla, 0), active[0].count)
			overPtr = &v
		}
		return []LatencyHistogramSeries{{
			Name:         active[0].name,
			Group:        active[0].group,
			IsOther:      active[0].isOther,
			Count:        active[0].count + active[0].notTimed,
			Errors:       active[0].errors,
			NotTimed:     active[0].notTimed,
			OverSlaCount: overPtr,
			P50Ms:        p50,
			P95Ms:        p95,
			P99Ms:        p99,
			Counts:       append([]int64(nil), totalCounts...),
		}}
	}
	bins := len(totalCounts)
	rawWeights := make([][]float64, len(active))
	expectedCounts := make([][]float64, len(active))
	outCounts := make([][]int64, len(active))
	for sIdx, acc := range active {
		rawWeights[sIdx] = acc.merge.rawBinWeights(edges)
		expectedCounts[sIdx] = make([]float64, bins)
		outCounts[sIdx] = make([]int64, bins)
	}
	type binShare struct {
		idx    int
		rem    float64
		weight float64
	}
	shares := make([]binShare, len(active))
	var totalBinSum int64
	for b := 0; b < bins; b++ {
		target := totalCounts[b]
		totalBinSum += target
		if target <= 0 {
			continue
		}
		var weightSum float64
		for sIdx := range active {
			w := math.Max(0, rawWeights[sIdx][b])
			weightSum += w
			shares[sIdx] = binShare{idx: sIdx, weight: w}
		}
		if weightSum <= 0 {
			for sIdx, acc := range active {
				w := float64(acc.count)
				weightSum += w
				shares[sIdx].weight = w
			}
		}
		var assigned int64
		for sIdx := range active {
			exact := float64(target) * (shares[sIdx].weight / weightSum)
			expectedCounts[sIdx][b] = exact
			floor := int64(math.Floor(exact))
			outCounts[sIdx][b] = floor
			assigned += floor
			shares[sIdx].rem = exact - float64(floor)
		}
		leftover := target - assigned
		if leftover > 0 {
			sort.Slice(shares, func(i, j int) bool {
				if shares[i].rem != shares[j].rem {
					return shares[i].rem > shares[j].rem
				}
				if shares[i].weight != shares[j].weight {
					return shares[i].weight > shares[j].weight
				}
				return shares[i].idx < shares[j].idx
			})
			for k := int64(0); k < leftover && int(k) < len(shares); k++ {
				outCounts[shares[k].idx][b]++
			}
		}
	}
	// Balance series row marginals while keeping every bin's column sum fixed at totalCounts[b].
	var totalSeriesCount int64
	rowSums := make([]int64, len(active))
	for sIdx, acc := range active {
		totalSeriesCount += acc.count
		for b := 0; b < bins; b++ {
			rowSums[sIdx] += outCounts[sIdx][b]
		}
	}
	if totalBinSum == totalSeriesCount {
		for {
			bestScore := math.Inf(-1)
			bestPlus, bestMinus, bestBin := -1, -1, -1
			for sPlus := range active {
				if rowSums[sPlus] <= active[sPlus].count {
					continue
				}
				for b := 0; b < bins; b++ {
					if outCounts[sPlus][b] <= 0 {
						continue
					}
					plusExcess := float64(outCounts[sPlus][b]) - expectedCounts[sPlus][b]
					for sMinus := range active {
						if rowSums[sMinus] >= active[sMinus].count {
							continue
						}
						score := plusExcess + (expectedCounts[sMinus][b] - float64(outCounts[sMinus][b]))
						if rawWeights[sMinus][b] > 0 {
							score += 1e6
						}
						if score > bestScore {
							bestScore = score
							bestPlus = sPlus
							bestMinus = sMinus
							bestBin = b
						}
					}
				}
			}
			if bestPlus < 0 {
				break
			}
			surplus := rowSums[bestPlus] - active[bestPlus].count
			deficit := active[bestMinus].count - rowSums[bestMinus]
			avail := outCounts[bestPlus][bestBin]
			step := min(avail, min(surplus, deficit)) / 2
			if step < 1 {
				step = 1
			}
			outCounts[bestPlus][bestBin] -= step
			outCounts[bestMinus][bestBin] += step
			rowSums[bestPlus] -= step
			rowSums[bestMinus] += step
		}
	}
	var seriesOverSla []int64
	if totalOverSla != nil && slaMs > 0 {
		seriesOverSla = make([]int64, len(active))
		target := max(*totalOverSla, 0)
		if target > 0 {
			overShares := make([]binShare, len(active))
			var overWeightSum float64
			for sIdx, acc := range active {
				w := min(max(acc.merge.rawCountAboveMs(slaMs), 0), float64(acc.count))
				overWeightSum += w
				overShares[sIdx] = binShare{idx: sIdx, weight: w}
			}
			eligiblePositive := overWeightSum > 0
			if !eligiblePositive {
				for sIdx, acc := range active {
					w := float64(acc.count)
					overWeightSum += w
					overShares[sIdx].weight = w
				}
			}
			var assignedOver int64
			for sIdx, acc := range active {
				if eligiblePositive && overShares[sIdx].weight <= 0 {
					continue
				}
				exact := float64(target) * (overShares[sIdx].weight / overWeightSum)
				floor := min(int64(math.Floor(exact)), acc.count)
				seriesOverSla[sIdx] = floor
				assignedOver += floor
				overShares[sIdx].rem = exact - float64(floor)
			}
			leftover := target - assignedOver
			if leftover > 0 {
				sort.Slice(overShares, func(i, j int) bool {
					if (overShares[i].weight > 0) != (overShares[j].weight > 0) {
						return overShares[i].weight > 0
					}
					if overShares[i].rem != overShares[j].rem {
						return overShares[i].rem > overShares[j].rem
					}
					if overShares[i].weight != overShares[j].weight {
						return overShares[i].weight > overShares[j].weight
					}
					return overShares[i].idx < overShares[j].idx
				})
				distributeOver := func(onlyPositive bool) {
					for leftover > 0 {
						progressed := false
						for _, share := range overShares {
							if leftover <= 0 {
								break
							}
							if onlyPositive && share.weight <= 0 {
								continue
							}
							if seriesOverSla[share.idx] < active[share.idx].count {
								seriesOverSla[share.idx]++
								leftover--
								progressed = true
							}
						}
						if !progressed {
							break
						}
					}
				}
				// First exhaust capacity among series with positive SLA weights; fall back
				// only if an externally supplied target exceeds breaching series capacity.
				distributeOver(eligiblePositive)
				if leftover > 0 && eligiblePositive {
					distributeOver(false)
				}
			}
		}
	}
	out := make([]LatencyHistogramSeries, len(active))
	for sIdx, acc := range active {
		p50, p95, p99 := seriesQuantiles(acc)
		var overPtr *int64
		if seriesOverSla != nil {
			v := seriesOverSla[sIdx]
			overPtr = &v
		}
		out[sIdx] = LatencyHistogramSeries{
			Name:         acc.name,
			Group:        acc.group,
			IsOther:      acc.isOther,
			Count:        acc.count + acc.notTimed,
			Errors:       acc.errors,
			NotTimed:     acc.notTimed,
			OverSlaCount: overPtr,
			P50Ms:        p50,
			P95Ms:        p95,
			P99Ms:        p99,
			Counts:       outCounts[sIdx],
		}
	}
	return out
}

// latencyBinIndex finds the bin of value among log-spaced edges.
func latencyBinIndex(edges []float64, value float64) int {
	bins := len(edges) - 1
	low, high := edges[0], edges[bins]
	if value <= low || bins == 1 {
		return 0
	}
	if value >= high {
		return bins - 1
	}
	index := int(math.Log(value/low) / math.Log(high/low) * float64(bins))
	return min(max(index, 0), bins-1)
}

// latencyLogEdges returns bins+1 log-spaced edges from low to high.
func latencyLogEdges(lowMs, highMs float64, bins int) []float64 {
	low := math.Max(lowMs, latencyDistributionFloorMs)
	high := math.Max(highMs, low)
	if high <= low*(1+1e-9) {
		return []float64{low, low * 1.01}
	}
	edges := make([]float64, bins+1)
	ratio := math.Log(high / low)
	for i := range edges {
		edges[i] = low * math.Exp(ratio*float64(i)/float64(bins))
	}
	edges[bins] = high
	return edges
}

// latencyColumns holds the overall distribution and one per time column.
type latencyColumns struct {
	start, end time.Time
	window     time.Duration
	overall    latencyMerge
	columns    []latencyMerge
}

// newLatencyColumns divides start..last into at most 120 columns, each a
// whole number of collection windows wide, so every interior column holds
// the same number of intervals.
func newLatencyColumns(start, last time.Time, window time.Duration) *latencyColumns {
	if window <= 0 {
		window = time.Second
	}
	windows := max(int(math.Round(float64(last.Sub(start))/float64(window))), 1)
	perColumn := (windows + latencyDistributionMaxTimeColumns - 1) / latencyDistributionMaxTimeColumns
	count := (windows + perColumn - 1) / perColumn
	end := start.Add(time.Duration(count*perColumn) * window)
	return &latencyColumns{start: start, end: end, window: window, columns: make([]latencyMerge, count)}
}

// midpoint places an interval, recorded at its end, at the middle of its
// window, so a timestamp's jitter cannot push it into the next column.
func (c *latencyColumns) midpoint(at time.Time, windowSeconds float64) time.Time {
	window := time.Duration(windowSeconds * float64(time.Second))
	if window <= 0 {
		window = c.window
	}
	return at.Add(-window / 2)
}

func (c *latencyColumns) columnFor(at time.Time) int {
	span := c.end.Sub(c.start)
	if span <= 0 || !at.After(c.start) {
		return 0
	}
	index := int(float64(at.Sub(c.start)) / float64(span) * float64(len(c.columns)))
	return min(max(index, 0), len(c.columns)-1)
}

// mergeMetric merges one archived metric in the chosen form and reports
// whether it had that form.
func (c *latencyColumns) mergeMetric(at time.Time, metric IntervalDistributionMetric, mode string) bool {
	column := &c.columns[c.columnFor(at)]
	if !c.overall.mergeMetric(metric, mode) {
		return false
	}
	column.mergeMetric(metric, mode)
	return true
}

// addValue adds one duration in nanoseconds (the archived-rows path).
func (c *latencyColumns) addValue(at time.Time, ns float64) {
	c.overall.addValue(ns)
	c.columns[c.columnFor(at)].addValue(ns)
}

// finish writes the histogram, curve and heatmap.
func (c *latencyColumns) finish(out *ArchiveLatencyDistribution, bins int, series []*latencySeriesAcc, slaMs float64) {
	if c.overall.count() == 0 {
		return
	}
	for _, p := range latencyDistributionQuantiles {
		out.PercentileCurve = append(out.PercentileCurve, LatencyPercentilePoint{P: p, Ms: roundLatencyMs(c.overall.quantileMs(p / 100))})
	}
	if slaMs > 0 {
		var totalOver int64
		var seriesCountSum int64
		var seriesOverSum float64
		var seriesOverCap int64
		for _, acc := range series {
			if acc != nil && acc.count > 0 {
				seriesCountSum += acc.count
				w := min(max(acc.merge.rawCountAboveMs(slaMs), 0), float64(acc.count))
				if w > 0 {
					seriesOverSum += w
					seriesOverCap += acc.count
				}
			}
		}
		if seriesCountSum == c.overall.count() && seriesCountSum > 0 {
			totalOver = min(int64(math.Round(seriesOverSum)), seriesOverCap)
		} else {
			totalOver = c.overall.countAboveMs(slaMs)
		}
		out.OverSlaCount = &totalOver
	}
	low, high := c.overall.boundsMs()
	edges := latencyLogEdges(low, high, bins)
	totalCounts := c.overall.binCounts(edges)
	out.Histogram = &LatencyHistogram{
		EdgesMs: roundLatencyEdges(edges),
		Counts:  totalCounts,
		Series:  reconcileHistogramSeriesCounts(totalCounts, series, edges, out.OverSlaCount, slaMs),
	}
	rowEdges := latencyLogEdges(low, high, min(bins, latencyDistributionMaxLatencyRows))
	heatmap := &LatencyHeatmap{LatencyEdgesMs: roundLatencyEdges(rowEdges), Counts: make([][]int64, len(c.columns))}
	span := c.end.Sub(c.start)
	for i := range c.columns {
		heatmap.TimeEdges = append(heatmap.TimeEdges, c.start.Add(time.Duration(float64(span)*float64(i)/float64(len(c.columns)))))
		if c.columns[i].count() == 0 {
			heatmap.Counts[i] = make([]int64, len(rowEdges)-1)
			continue
		}
		heatmap.Counts[i] = c.columns[i].binCounts(rowEdges)
	}
	heatmap.TimeEdges = append(heatmap.TimeEdges, c.end)
	out.Heatmap = heatmap
}

func roundLatencyMs(value float64) float64 {
	return math.Round(value*1000) / 1000
}

func roundLatencyEdges(edges []float64) []float64 {
	out := make([]float64, len(edges))
	for i, edge := range edges {
		out[i] = roundLatencyMs(edge)
	}
	return out
}

// latencyScalarAccumulator combines intervals that kept only their four
// scalar percentiles. Percentiles cannot be merged, so the curve is the
// count-weighted mean of each and is reported with quality "scalar".
type latencyScalarAccumulator struct {
	count              float64
	p50, p90, p95, p99 float64
	anyValue           bool
}

func (a *latencyScalarAccumulator) add(metric IntervalDistributionMetric) {
	weight := float64(metric.timed())
	a.count += weight
	a.p50 += metric.P50 * weight
	a.p90 += metric.P90 * weight
	a.p95 += metric.P95 * weight
	a.p99 += metric.P99 * weight
	a.anyValue = true
}

func (a *latencyScalarAccumulator) curve() []LatencyPercentilePoint {
	if !a.anyValue || a.count <= 0 {
		return []LatencyPercentilePoint{}
	}
	return []LatencyPercentilePoint{
		{P: 50, Ms: roundLatencyMs(a.p50 / a.count)},
		{P: 90, Ms: roundLatencyMs(a.p90 / a.count)},
		{P: 95, Ms: roundLatencyMs(a.p95 / a.count)},
		{P: 99, Ms: roundLatencyMs(a.p99 / a.count)},
	}
}

// latencyDistributionRow decodes the transaction-row fields a group-filtered
// distribution reads.
type latencyDistributionRow struct {
	Timestamp           time.Time `json:"timestamp"`
	ActionName          string    `json:"action_name"`
	Group               string    `json:"group"`
	DurationMs          float64   `json:"duration_ms"`
	Success             bool      `json:"success"`
	Population          string    `json:"population"`
	BusinessTransaction bool      `json:"business_transaction"`
	DependencyType      string    `json:"dependency_type"`
	// PropertyDimensions tell the rows that were not timed.
	PropertyDimensions map[string]string `json:"property_dimensions"`
}

// latencyRowScanMaxRecords and latencyRowScanMaxBytes bound the rows a
// group-filtered distribution reads: the archive query budget. Variables so
// tests can reach them without huge fixtures.
var (
	latencyRowScanMaxRecords       = maxArchiveQueryRecords
	latencyRowScanMaxBytes   int64 = maxArchiveQueryBytes
)

// forEachLatencyRow streams the archived transaction rows under the latency
// row budget; past it, it returns an *archiveScanBudgetError.
func forEachLatencyRow(ctx context.Context, record *storage.RunArchiveRecord, fn func(*latencyDistributionRow) error) error {
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return err
	}
	defer lease.Release()
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		return err
	}
	file, _, err := openArchiveArtifactForRead(record.ArchivePath, manifest.TransactionsFile)
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := newArchiveJSONLScanner(file)
	budget := newArchiveScanBudget(ctx, latencyRowScanMaxRecords, latencyRowScanMaxBytes)
	for scanner.Scan() {
		if err := budget.Observe(scanner.Bytes()); err != nil {
			return err
		}
		var row latencyDistributionRow
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			return err
		}
		if err := fn(&row); err != nil {
			return err
		}
	}
	return scanner.Err()
}

// mergeLatencyRows builds a group's distribution from the archived
// transaction rows (quality "rows"), in the time columns the interval
// distributions span.
func mergeLatencyRows(ctx context.Context, record *storage.RunArchiveRecord, query latencyDistributionQuery, selected func(string) bool, start, end time.Time, window time.Duration, out *ArchiveLatencyDistribution) error {
	want := latencyPopulationTransaction
	if query.population == latencyPopulationAction {
		want = latencyPopulationAction
	}
	columns := newLatencyColumns(start, end, window)
	intervals := map[int]struct{}{}
	byName := make(map[string]*latencySeriesAcc)
	var overflowAcc *latencySeriesAcc
	err := forEachLatencyRow(ctx, record, func(row *latencyDistributionRow) error {
		if row.Group != query.group || !query.inWindow(row.Timestamp.UTC()) || !selected(row.ActionName) {
			return nil
		}
		if eventPopulation(row.Population, row.BusinessTransaction, row.DependencyType) != want {
			return nil
		}
		if math.IsNaN(row.DurationMs) || math.IsInf(row.DurationMs, 0) || row.DurationMs < 0 {
			return nil
		}
		at := row.Timestamp.UTC()
		ns := row.DurationMs * float64(time.Millisecond)
		notTimed := protocol.DeviceRowNotTimed(row.PropertyDimensions)
		if !notTimed {
			columns.addValue(at, ns)
		}
		intervals[columns.columnFor(at)] = struct{}{}
		var acc *latencySeriesAcc
		if row.ActionName == latencyOverflowKey {
			if overflowAcc == nil {
				overflowAcc = &latencySeriesAcc{name: "Other", group: query.group, isOther: true}
			}
			acc = overflowAcc
		} else {
			acc = byName[row.ActionName]
			if acc == nil {
				if len(byName) < latencyDistributionMaxNames {
					acc = &latencySeriesAcc{name: row.ActionName, group: query.group}
					byName[row.ActionName] = acc
				} else {
					if overflowAcc == nil {
						overflowAcc = &latencySeriesAcc{name: "Other", group: query.group, isOther: true}
					}
					acc = overflowAcc
				}
			}
		}
		if notTimed {
			acc.notTimed++
			out.NotTimed++
		} else {
			acc.merge.addValue(ns)
			acc.count++
		}
		if !row.Success {
			acc.errors++
		}
		out.Count++
		if !row.Success {
			out.Errors++
		}
		return nil
	})
	// A long run's rows can exceed the archive scan budget: what was merged
	// is returned, marked incomplete.
	var budget *archiveScanBudgetError
	if errors.As(err, &budget) {
		out.Incomplete, err = true, nil
	}
	if err != nil {
		return err
	}
	if out.Count == 0 {
		return nil
	}
	var candidates []*latencySeriesAcc
	if len(query.names) > 0 {
		for _, name := range query.names {
			if name == latencyOverflowKey {
				continue
			}
			if acc := byName[name]; acc != nil && acc.count > 0 {
				candidates = append(candidates, acc)
			}
		}
	} else {
		candidates = make([]*latencySeriesAcc, 0, len(byName))
		for _, acc := range byName {
			if acc.count > 0 {
				candidates = append(candidates, acc)
			}
		}
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].count != candidates[j].count {
				return candidates[i].count > candidates[j].count
			}
			return candidates[i].name < candidates[j].name
		})
	}
	var orderedSeries []*latencySeriesAcc
	limit := len(candidates)
	if len(candidates) > latencyDistributionMaxSeries || (overflowAcc != nil && len(candidates) >= latencyDistributionMaxSeries) {
		limit = latencyDistributionMaxSeries - 1
	}
	if limit < len(candidates) && overflowAcc == nil {
		overflowAcc = &latencySeriesAcc{name: "Other", group: query.group, isOther: true}
	}
	orderedSeries = append(orderedSeries, candidates[:limit]...)
	for _, tail := range candidates[limit:] {
		overflowAcc.merge.mergeFrom(&tail.merge)
		overflowAcc.count += tail.count
		overflowAcc.errors += tail.errors
		overflowAcc.notTimed += tail.notTimed
	}
	if overflowAcc != nil && overflowAcc.count > 0 {
		orderedSeries = append(orderedSeries, overflowAcc)
	}
	out.Intervals = len(intervals)
	if out.Count == out.NotTimed {
		return nil
	}
	out.Quality = latencyQualityRows
	columns.finish(out, query.bins, orderedSeries, query.slaMs)
	return nil
}
