package api

import (
	"cmp"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Protocol limitations: page resources not read, or hosts not judged, and
// databases archived by their driver's name alone.
const (
	limitationBrowserPartial     = "browser_dependencies_partial"
	limitationBrowserHostsCut    = "browser_hosts_cut"
	limitationDatabaseUnresolved = "database_target_unresolved"
)

// maxProtocolCells bounds the per-interval sums one run's protocol collector
// holds (16 bytes each); over it the windows widen, and then the least busy
// dependencies give way. A variable so tests can reach it.
var maxProtocolCells = 1 << 20

// databaseDrivers are the driver names archives held instead of a database's
// host. SQLite has no host, so its name is not one of them.
var databaseDrivers = []string{"pgx", "postgres", "postgresql", "mysql", "odbc", "oracle", "sqlserver"}

// protocolMeasure is one series a protocol's dependency gives.
type protocolMeasure struct {
	protocol, name, kind, measures, unit, role string
	// rate says the measure counts events among observations, in percent.
	rate bool
}

// protocolMeasures are what protocols record of a dependency besides what an
// HTTP request does. Times are causes; what is counted, or is the client's own
// work, is detail. A page host's failures are a cause too, as an HTTP
// dependency's are.
var protocolMeasures = [...]protocolMeasure{
	measureQuery:         {"database", "query_ms", rca.SeriesLatency, signatures.KindDownstreamLatency, "ms", rca.RoleCause, false},
	measureCall:          {"grpc", "call_ms", rca.SeriesLatency, signatures.KindDownstreamLatency, "ms", rca.RoleCause, false},
	measureFirstMessage:  {"grpc", "first_message_ms", rca.SeriesLatency, signatures.KindDownstreamLatency, "ms", rca.RoleCause, false},
	measureDeadline:      {"grpc", "deadline_exceeded_rate", rca.SeriesClient, "", "%", rca.RoleDetail, true},
	measureHandshake:     {"websocket", "handshake_ms", rca.SeriesLatency, signatures.KindConnect, "ms", rca.RoleCause, false},
	measurePing:          {"websocket", "ping_rtt_ms", rca.SeriesLatency, signatures.KindDownstreamLatency, "ms", rca.RoleCause, false},
	measureWriteWait:     {"websocket", "write_wait_ms", rca.SeriesLatency, signatures.KindDownstreamLatency, "ms", rca.RoleCause, false},
	measureReconnects:    {"websocket", "reconnects", rca.SeriesClient, "", rca.SeriesUnitPer100Requests, rca.RoleDetail, true},
	measureEnclosing:     {"java_http", "enclosing_ms", rca.SeriesLatency, signatures.KindDownstreamLatency, "ms", rca.RoleCause, false},
	measureEncoding:      {"java_http", "encoding_ms", rca.SeriesLatency, "", "ms", rca.RoleDetail, false},
	measurePageTotal:     {rca.DependencyBrowser, "total_ms", rca.SeriesLatency, signatures.KindDownstreamLatency, "ms", rca.RoleCause, false},
	measurePageErrorRate: {rca.DependencyBrowser, "error_rate", rca.SeriesErrorRate, signatures.KindDownstreamErrors, "%", rca.RoleCause, true},
}

const (
	measureQuery = iota
	measureCall
	measureFirstMessage
	measureDeadline
	measureHandshake
	measurePing
	measureWriteWait
	measureReconnects
	measureEnclosing
	measureEncoding
	measurePageTotal
	measurePageErrorRate
)

// protocolCell is one window's observations of a measure.
type protocolCell struct {
	window, count int32
	sum           float64
}

// protocolCounts are a measure's observations, in window order.
type protocolCounts struct {
	cells   []protocolCell
	total   int
	squares float64
}

// add counts one row's part of a measure: sum over n observations.
func (p *protocolCounts) add(window int, sum float64, n int) (grew int) {
	at := len(p.cells)
	if at > 0 && p.cells[at-1].window >= int32(window) {
		at, _ = slices.BinarySearchFunc(p.cells, int32(window), func(c protocolCell, w int32) int { return cmp.Compare(c.window, w) })
	}
	if at == len(p.cells) || p.cells[at].window != int32(window) {
		p.cells = slices.Insert(p.cells, at, protocolCell{window: int32(window)})
		grew = 1
	}
	p.cells[at].count = addCount(p.cells[at].count, int64(n))
	p.cells[at].sum += sum
	p.total += n
	p.squares += sum * sum
	return grew
}

// joinProtocolCells moves cells to the windows theirs went to.
func joinProtocolCells(cells []protocolCell, to func(int32) int32) []protocolCell {
	var out []protocolCell
	for _, cell := range cells {
		cell.window = to(cell.window)
		if n := len(out); n > 0 && out[n-1].window == cell.window {
			out[n-1].count, out[n-1].sum = addCount(out[n-1].count, int64(cell.count)), out[n-1].sum+cell.sum
		} else {
			out = append(out, cell)
		}
	}
	return slices.Clip(out)
}

// protocolTarget is one dependency as its protocol's results describe it.
type protocolTarget struct {
	label, target string
	page          bool
	rows          int
	canceled      int
	// timed says requests recorded the server's time, which then judges the
	// dependency instead of a time around the whole call.
	timed  bool
	counts [len(protocolMeasures)]*protocolCounts
}

// protocolCollector reads what database, gRPC, WebSocket, Java and browser
// actions recorded of the dependencies they reached. An HTTP dependency's
// series need a time to first byte, which none of these rows has; the hosts a
// browser's page loaded from are only in its network entries.
type protocolCollector struct {
	rows    rcaRowWindows
	file    string
	targets map[string]*protocolTarget
	hosts   int
	cells   int
	peer    *protocolCollector

	// pageHosts are the hosts of the row last added.
	pageHosts []string
	// actions are the browser actions of each group of VUsers.
	actions map[string][]string
	// console counts the pages' console errors, on the grid events use.
	console        *providerEvents
	consoleErrors  map[int]int32
	consoleActions []string

	dropped                        map[string]bool
	overflowTargets, overflowHosts bool
	// cutRows had more entries than are read, bareRows none, and censored
	// entries were still loading when their action ended.
	pageRows, cutRows, bareRows, censored int
	// canceled entries were given up by the page, or with it.
	canceled int
	// untiedRows are of actions past the bound on those page metrics are tied to.
	untiedRows int
	unresolved map[string]bool
	maxPoints  int
}

func newProtocolCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord, levels []rca.LoadLevel) *protocolCollector {
	c := &protocolCollector{rows: newRCARowWindows(manifest, summaries), file: manifest.TransactionsFile, targets: map[string]*protocolTarget{}, dropped: map[string]bool{}, actions: map[string][]string{},
		console: newProviderEvents(manifest, summaries, levels, nil), consoleErrors: map[int]int32{}, unresolved: map[string]bool{}}
	c.rows.levels = levels
	return c
}

func (c *protocolCollector) target(kind, target string) *protocolTarget {
	label := rca.DependencyLabel(kind, target)
	t := c.targets[label]
	page := kind == rca.DependencyBrowser
	switch {
	case t != nil || c.dropped[label]:
		return t
	case page && c.hosts >= rca.MaxBrowserHostCandidates:
		c.overflowHosts = true
		return nil
	case !page && len(c.targets)-c.hosts >= rca.MaxDependencyCandidates:
		c.overflowTargets = true
		return nil
	}
	t = &protocolTarget{label: label, target: target, page: page}
	c.targets[label] = t
	if page {
		c.hosts++
	}
	return t
}

func (c *protocolCollector) count(t *protocolTarget, measure, window int, sum float64, n int) {
	if t.counts[measure] == nil {
		t.counts[measure] = &protocolCounts{}
	}
	c.cells += t.counts[measure].add(window, sum, n)
}

func (c *protocolCollector) add(tx *TransactionEvent) {
	c.pageHosts = nil
	if tx.Interrupted || eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType) != "action" {
		return
	}
	window := c.rows.index(tx)
	if tx.DependencyType == "" {
		c.addPage(tx, window)
	} else if tx.DependencyTarget != "" {
		c.addCall(tx, window)
	}
	if c.cells > maxProtocolCells {
		c.relieve()
	}
}

// addCall reads a request's own diagnostics.
func (c *protocolCollector) addCall(tx *TransactionEvent, window int) {
	kind := strings.ToLower(tx.DependencyType)
	if window < 0 || !slices.ContainsFunc(protocolMeasures[:measurePageTotal], func(m protocolMeasure) bool { return m.protocol == kind }) {
		return
	}
	if kind == "database" && databaseDriverTarget(tx.DependencyTarget) && len(c.unresolved) < rca.MaxDependencyCandidates {
		c.unresolved[tx.DependencyTarget] = true
	}
	t := c.target(tx.DependencyType, tx.DependencyTarget)
	if t == nil {
		return
	}
	t.rows++
	t.timed = t.timed || tx.TTFBMs > 0
	ms := func(measure int, v *float64) {
		if v != nil {
			c.count(t, measure, window, timeAnatomyPos(*v), 1)
		}
	}
	flag := func(measure int, n int64) { c.count(t, measure, window, float64(n)*100, 1) }
	telemetry := tx.ServerTelemetry
	if telemetry == nil {
		telemetry = &protocol.ServerTelemetry{}
	}
	switch kind {
	case "database":
		ms(measureQuery, &tx.DurationMs)
	case "grpc":
		d := telemetry.GRPC
		if !d.Valid() {
			return
		}
		// How long a stream stays open is the script's doing; how soon its
		// first message came is the server's.
		if d.Mode == "unary" || d.Mode == "client_stream" {
			ms(measureCall, &d.CallMs)
		} else {
			ms(measureFirstMessage, d.FirstMessageMs)
		}
		if d.StatusCode != nil {
			const deadlineExceeded = 4
			exceeded := int64(0)
			if *d.StatusCode == deadlineExceeded {
				exceeded = 1
			}
			flag(measureDeadline, exceeded)
		}
	case "websocket":
		d := telemetry.WebSocket
		if !d.Valid() {
			return
		}
		ms(measureHandshake, d.HandshakeMs)
		ms(measureWriteWait, d.WriteWaitMs)
		if len(d.PingRTTMs) > 0 {
			sum := 0.0
			for _, v := range d.PingRTTMs {
				sum += v
			}
			// Pings of one action are alike, so they are one observation.
			mean := sum / float64(len(d.PingRTTMs))
			ms(measurePing, &mean)
		}
		flag(measureReconnects, min(d.Reconnects, maxRowAttempts))
	case "java_http":
		d := telemetry.JavaHTTP
		if !d.Valid() {
			return
		}
		ms(measureEnclosing, &d.EnclosingMs)
		if d.Base64DecodeMs != nil && d.Base64EncodeMs != nil {
			encoding := *d.Base64DecodeMs + *d.Base64EncodeMs
			ms(measureEncoding, &encoding)
		}
	}
}

// pageHost is the host a network entry was fetched from, or "": a data or
// extension URL has none, and nothing else of an address is kept.
func pageHost(address string) string {
	scheme, _, ok := strings.Cut(address, "://")
	if !ok || !slices.Contains([]string{"http", "https", "ws", "wss"}, strings.ToLower(scheme)) {
		return ""
	}
	key, ok := parseArchiveDependencyTarget(rca.DependencyBrowser, address)
	if !ok || strings.ContainsAny(key.host, "[]{}<>*,\\ ") {
		return ""
	}
	return key.host
}

// addPage reads what a browser action's page loaded, as one observation of each
// host: the resources of one page load share its fate.
func (c *protocolCollector) addPage(tx *TransactionEvent, window int) {
	entries, console := tx.NetworkEntries, tx.ConsoleEntries
	if tx.Snapshot != nil {
		if len(entries) == 0 {
			entries = tx.Snapshot.NetworkEntries
		}
		if len(console) == 0 {
			console = tx.Snapshot.ConsoleEntries
		}
	}
	if len(entries)+len(console) == 0 && tx.PageURL == "" {
		return
	}
	c.addConsole(tx, console)
	c.pageRows++
	if len(entries) == 0 {
		c.bareRows++
		return
	}
	if actions, known := c.actions[tx.Group]; !slices.Contains(actions, tx.ActionName) {
		if len(actions) < rca.MaxBrowserSymptomActions && (known || len(c.actions) < rca.MaxBrowserSymptomActions) {
			c.actions[tx.Group] = append(actions, tx.ActionName)
		} else {
			c.untiedRows++
		}
	}
	if len(entries) > rca.MaxBrowserRowEntries {
		c.cutRows++
		entries = entries[:rca.MaxBrowserRowEntries]
	}
	type load struct {
		requests, failed, timed, canceled int
		ms                                float64
	}
	loads := map[string]*load{}
	for i := range entries {
		entry := &entries[i]
		host := pageHost(entry.URL)
		if host == "" {
			continue
		}
		if entry.BrowserEvidence != nil && entry.BrowserEvidence.State == "censored" {
			c.censored++
			continue
		}
		l := loads[host]
		if l == nil {
			l = &load{}
			loads[host] = l
			c.pageHosts = append(c.pageHosts, host)
		}
		// A navigation that left the page cancels what it was loading: that
		// is no error, and how long it would have taken is not known.
		if entry.FailureKind == "canceled" {
			l.canceled++
			continue
		}
		l.requests++
		cached := entry.BrowserEvidence != nil && entry.BrowserEvidence.Cache != nil && *entry.BrowserEvidence.Cache
		if entry.FailureKind != "" || entry.StatusCode >= 400 || entry.BrowserEvidence != nil && entry.BrowserEvidence.State == "failed" {
			l.failed++
		}
		if ms := timeAnatomyPos(entry.DurationMs); ms > 0 && !cached {
			l.timed++
			l.ms += ms
		}
	}
	c.pageHosts = slices.DeleteFunc(c.pageHosts, func(host string) bool {
		t := c.target(rca.DependencyBrowser, host)
		if t == nil {
			return true
		}
		l := loads[host]
		if l.canceled > 0 {
			c.canceled += l.canceled
			t.canceled += l.canceled
		}
		if window >= 0 && l.requests > 0 {
			t.rows++
			c.count(t, measurePageErrorRate, window, float64(l.failed)*100, l.requests)
			if l.timed > 0 {
				c.count(t, measurePageTotal, window, l.ms/float64(l.timed), 1)
			}
		}
		return false
	})
}

func (c *protocolCollector) addConsole(tx *TransactionEvent, entries []protocol.ConsoleEntry) {
	if len(c.console.levels) == 0 {
		return
	}
	for _, entry := range entries {
		at := entry.Timestamp
		if at.IsZero() {
			at = tx.Timestamp
		}
		if level := strings.ToLower(entry.Level); level != "error" && level != "assert" || !c.console.inRange(at) {
			continue
		}
		c.consoleErrors[int(at.Sub(c.console.from)/c.console.bucket)]++
		if !slices.Contains(c.consoleActions, tx.ActionName) && len(c.consoleActions) < rca.MaxBrowserSymptomActions {
			c.consoleActions = append(c.consoleActions, tx.ActionName)
		}
	}
}

// relieve widens the windows until a quarter of the memory bound is free, and
// then drops the least busy dependencies.
func (c *protocolCollector) relieve() {
	target := maxProtocolCells / 4 * 3
	for c.cells > target {
		to := c.rows.widen()
		if to == nil {
			break
		}
		c.cells = 0
		for _, t := range c.targets {
			for _, counts := range t.counts {
				if counts != nil {
					counts.cells = joinProtocolCells(counts.cells, func(w int32) int32 { return to[w] })
					c.cells += len(counts.cells)
				}
			}
		}
	}
	ordered := c.busiest(false)
	ordered = append(ordered, c.busiest(true)...)
	slices.SortStableFunc(ordered, func(a, b *protocolTarget) int { return cmp.Compare(b.rows, a.rows) })
	for i := len(ordered) - 1; i > 0 && c.cells > target; i-- {
		for _, counts := range ordered[i].counts {
			if counts != nil {
				c.cells -= len(counts.cells)
			}
		}
		c.dropped[ordered[i].label] = true
		delete(c.targets, ordered[i].label)
	}
}

// busiest lists the page hosts, or the other dependencies, by rows.
func (c *protocolCollector) busiest(pages bool) []*protocolTarget {
	var out []*protocolTarget
	for _, t := range c.targets {
		if t.page == pages {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b *protocolTarget) int {
		return cmp.Or(cmp.Compare(b.rows, a.rows), cmp.Compare(a.label, b.label))
	})
	return out
}

func (c *protocolCollector) judged() []*protocolTarget {
	calls, pages := c.busiest(false), c.busiest(true)
	return slices.Concat(calls[:min(len(calls), rca.MaxDependencies)], pages[:min(len(pages), rca.MaxBrowserHosts)])
}

// judgedHosts are the page hosts whose series are judged.
func (c *protocolCollector) judgedHosts() map[string]bool {
	out := map[string]bool{}
	for _, t := range c.judged() {
		if t.page {
			out[t.target] = true
		}
	}
	return out
}

// boundPoints shares the points the collector's series may have between them.
func (c *protocolCollector) boundPoints() {
	n := 0
	for _, t := range c.judged() {
		for _, counts := range t.counts {
			if counts != nil && counts.total >= rca.DependencyMinRequests {
				n++
			}
		}
	}
	c.maxPoints = rowSeriesPoints(n)
}

func (c *protocolCollector) needsOf(counts *protocolCounts) (int, rowNeeds) {
	first := int(counts.cells[0].window)
	windows := make([]int, len(c.rows.windows)-first)
	for _, cell := range counts.cells {
		windows[int(cell.window)-first] = int(cell.count)
	}
	return first, c.rows.needs(first, windows, rca.DependencyMinRequests, rca.RatePoolRequests, c.maxPoints)
}

// series are what the protocols recorded of the busiest dependencies: means
// and rates over each window's rows, on windows that hold enough of them.
func (c *protocolCollector) series() (causes, detail []rca.Series, limitations []rca.Limitation) {
	c.boundPoints()
	if c.peer != nil {
		c.peer.boundPoints()
	}
	sparse := 0
	for _, t := range c.judged() {
		for i, m := range protocolMeasures {
			counts := t.counts[i]
			if counts == nil || m.rate && m.role == rca.RoleDetail && counts.squares == 0 {
				// It never happened.
				continue
			}
			role, measures := m.role, m.measures
			if i == measureEnclosing && t.timed {
				role, measures = rca.RoleDetail, ""
			}
			s, enough := c.measure(t, i, counts)
			if !enough && role == rca.RoleCause {
				sparse++
			}
			if len(s.Points) == 0 {
				continue
			}
			s.Role, s.Measures = role, measures
			if role == rca.RoleDetail {
				detail = append(detail, s)
			} else {
				causes = append(causes, s)
			}
		}
	}
	if s, ok := c.consoleSeries(); ok {
		detail = append(detail, s)
	}
	return causes, detail, append(c.limitations(sparse), c.unresolvedLimitation()...)
}

// measure builds one series, and says whether most windows held enough.
func (c *protocolCollector) measure(t *protocolTarget, measure int, counts *protocolCounts) (rca.Series, bool) {
	m := protocolMeasures[measure]
	if counts.total < rca.DependencyMinRequests {
		return rca.Series{}, false
	}
	first, needs := c.needsOf(counts)
	grid := needs.agree(nil)
	if c.peer != nil {
		if other := c.peer.targets[t.label]; other != nil && other.counts[measure] != nil {
			_, theirs := c.peer.needsOf(other.counts[measure])
			grid = needs.agree(&theirs)
		}
	}
	windows, to := c.rows.join(first, grid)
	cells := joinProtocolCells(counts.cells, func(w int32) int32 { return to[int(w)-first] })
	s := rca.Series{ID: rca.NodeDependency + "/" + t.label + "/" + m.protocol + "/" + m.name, Kind: m.kind, Unit: m.unit, Observation: rca.ObservationInterval, Bucket: grid.widest, Widths: c.rows.levelWidths(grid),
		Nodes: []string{rca.DependencyNodeID(t.label)}, Evidence: rca.EvidenceRef{Kind: "archive_row", Locator: c.file + "#dependency=" + url.QueryEscape(t.label) + "&metric=" + m.name}}
	noise, sum := samplingNoise{squares: counts.squares}, 0.0
	for _, cell := range cells {
		noise.window(cell.sum, int(cell.count))
		sum += cell.sum
	}
	if !m.rate {
		s.Noise = noise.deviation()
	} else if sum > 0 {
		// A row's failures come together, so each counts by its square.
		s.Dispersion = counts.squares / sum
	} else {
		s.Dispersion = 100
	}
	points, valid := make([]rca.SeriesPoint, len(windows)), false
	for i, w := range windows {
		points[i].At = w.start
	}
	for _, cell := range cells {
		if cell.count >= rca.DependencyMinRequests {
			p := &points[cell.window]
			p.Value, p.Valid, p.Count, valid = cell.sum/float64(cell.count), true, cell.count, true
		}
	}
	if !valid {
		return s, false
	}
	s.Points = points
	return s, needs.share() >= 0.5
}

// consoleSeries counts the console errors of the run's pages. They say how the
// page fared, not what slowed it, so they are detail.
func (c *protocolCollector) consoleSeries() (rca.Series, bool) {
	if len(c.consoleErrors) == 0 {
		return rca.Series{}, false
	}
	s := rca.Series{ID: rca.SeriesEvent + "/" + rca.DependencyBrowser + "/console_error", Kind: rca.SeriesEvent, Events: rca.EventsNoisy, Unit: rca.SeriesUnitEvents, Role: rca.RoleDetail, Observation: rca.ObservationInterval,
		Bucket: c.console.bucket, Evidence: rca.EvidenceRef{Kind: "archive_row", Locator: c.file + "#console=error"}, Points: c.console.points(c.consoleErrors)}
	for _, action := range slices.Sorted(slices.Values(c.consoleActions)) {
		s.Nodes = append(s.Nodes, rca.ActionNodeID(action))
	}
	return s, true
}

// mostCanceled names the hosts most of the canceled resources were of.
func (c *protocolCollector) mostCanceled() string {
	hosts := slices.DeleteFunc(c.busiest(true), func(t *protocolTarget) bool { return t.canceled == 0 })
	slices.SortStableFunc(hosts, func(a, b *protocolTarget) int { return cmp.Compare(b.canceled, a.canceled) })
	var names []string
	for _, t := range hosts[:min(len(hosts), 3)] {
		names = append(names, fmt.Sprintf("%d of %s", t.canceled, t.target))
	}
	if len(names) == 0 {
		return ""
	}
	return " (" + strings.Join(names, ", ") + ")"
}

func (c *protocolCollector) limitations(sparse int) []rca.Limitation {
	var out []rca.Limitation
	droppedHosts := 0
	for label := range c.dropped {
		if strings.HasPrefix(label, rca.DependencyBrowser+":") {
			droppedHosts++
		}
	}
	if n := c.hosts - droppedHosts - rca.MaxBrowserHosts; n > 0 || droppedHosts > 0 || c.overflowHosts {
		detail := fmt.Sprintf("the %d busiest hosts pages loaded from were judged; %d more were left out", min(c.hosts-droppedHosts, rca.MaxBrowserHosts), max(n, 0)+droppedHosts)
		if c.overflowHosts {
			detail += fmt.Sprintf(", and so were those first seen after %d", rca.MaxBrowserHostCandidates)
		}
		out = append(out, rca.Limitation{Code: limitationBrowserHostsCut, Detail: detail})
	}
	if n := len(c.dropped) - droppedHosts; n > 0 {
		out = append(out, rca.Limitation{Code: limitationDependencyCandidatesCut, Detail: fmt.Sprintf("what protocols recorded of %d dependencies, the least busy, was left out: even on windows of %s the others filled the collector's memory bound", n, c.rows.width)})
	}
	var partial []string
	if c.cutRows > 0 {
		partial = append(partial, fmt.Sprintf("%d loaded more than the %d resources read of each", c.cutRows, rca.MaxBrowserRowEntries))
	}
	if c.bareRows > 0 {
		partial = append(partial, fmt.Sprintf("%d archived none of what they loaded", c.bareRows))
	}
	if c.censored > 0 {
		partial = append(partial, fmt.Sprintf("%d resources were still loading when their action ended", c.censored))
	}
	if c.canceled > 0 {
		partial = append(partial, fmt.Sprintf("%d resources were given up when the page was left%s, for which no time or error is known", c.canceled, c.mostCanceled()))
	}
	if len(partial) > 0 {
		out = append(out, rca.Limitation{Code: limitationBrowserPartial, Detail: fmt.Sprintf("of %d browser actions, %s; so what is counted of their hosts is a lower bound", c.pageRows, strings.Join(partial, ", "))})
	}
	if c.untiedRows > 0 {
		out = append(out, rca.Limitation{Code: limitationBrowserPartial, Detail: fmt.Sprintf("%d browser actions were of names past the first %d of their group, or of groups past the first %d; page metrics are tied to none of those", c.untiedRows, rca.MaxBrowserSymptomActions, rca.MaxBrowserSymptomActions)})
	}
	if sparse > 0 {
		out = append(out, rca.Limitation{Code: limitationDependencySparse, Detail: fmt.Sprintf("%d times and rates protocols recorded of their dependencies had fewer than %d requests in most windows, however wide, so changes of those may be missed", sparse, rca.DependencyMinRequests)})
	}
	if len(c.targets) > 0 && c.rows.width > c.rows.base {
		out = append(out, rca.Limitation{Code: limitationRowWindowsWidened, Detail: fmt.Sprintf("what protocols recorded was counted on windows of %s instead of %s, to stay within the collector's memory bound", c.rows.width, c.rows.base)})
	}
	return out
}

func (c *protocolCollector) unresolvedLimitation() []rca.Limitation {
	if len(c.unresolved) == 0 {
		return nil
	}
	return []rca.Limitation{{Code: limitationDatabaseUnresolved, Detail: "the archive names a database by its driver alone (" + nameSources(slices.Sorted(maps.Keys(c.unresolved))) + "), so databases on different hosts are not told apart and none is matched to a monitored one by name"}}
}

// attachPages says which actions a page metric is about: those of its group's
// browsers.
func (c *protocolCollector) attachPages(documents []rca.Series) {
	for i := range documents {
		if documents[i].Document == nil {
			continue
		}
		for _, action := range slices.Sorted(slices.Values(c.actions[documents[i].Document.Group])) {
			documents[i].Nodes = append(documents[i].Nodes, rca.ActionNodeID(action))
		}
	}
}

// databaseDriverTarget reports whether a database is named by its driver alone.
func databaseDriverTarget(target string) bool {
	return slices.Contains(databaseDrivers, strings.ToLower(target))
}

// soleDatabase is the one database a run's rows named, or "".
func (c *rcaRowCollectors) soleDatabase() string {
	found := ""
	for label := range c.dependencies.dependencies {
		if target, ok := strings.CutPrefix(label, "database:"); ok {
			if found != "" {
				return ""
			}
			found = target
		}
	}
	return found
}

// aliasDatabaseDriver names a baseline's only database as the run does when one
// of the two archives has its driver's name in place of its host.
func aliasDatabaseDriver(run, baseline *rcaRowCollectors) {
	ours, theirs := run.soleDatabase(), baseline.soleDatabase()
	if ours == "" || theirs == "" || ours == theirs || databaseDriverTarget(ours) == databaseDriverTarget(theirs) || ours == "sqlite" || theirs == "sqlite" {
		return
	}
	from, to := "database:"+theirs, "database:"+ours
	if d := baseline.dependencies.dependencies[from]; d != nil && !baseline.dependencies.dropped[from] {
		d.label = to
		delete(baseline.dependencies.dependencies, from)
		baseline.dependencies.dependencies[to] = d
	}
	if t := baseline.protocols.targets[from]; t != nil {
		t.label, t.target = to, ours
		delete(baseline.protocols.targets, from)
		baseline.protocols.targets[to] = t
	}
	baseline.instances.rename(from, to)
}

// aliasDatabaseMappings applies the decisions made about a database when
// archives named it by its driver to the one database host the run reached.
func aliasDatabaseMappings(mappings []rca.GraphMapping, calls []rca.GraphCall) []rca.GraphMapping {
	host := ""
	for _, call := range calls {
		if call.DependencyType != "database" || call.Target == "" || call.Target == host {
			continue
		}
		if host != "" {
			return mappings
		}
		host = call.Target
	}
	if host == "" || host == "sqlite" || databaseDriverTarget(host) {
		return mappings
	}
	label := rca.DependencyLabel("database", host)
	out := slices.Clone(mappings)
	for _, m := range mappings {
		driver, ok := strings.CutPrefix(m.Dependency, "database:")
		if !ok || !databaseDriverTarget(driver) || slices.ContainsFunc(mappings, func(other rca.GraphMapping) bool { return other.Dependency == label }) {
			continue
		}
		m.Dependency = label
		out = append(out, m)
	}
	return out
}
