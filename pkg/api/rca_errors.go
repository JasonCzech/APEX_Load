package api

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unsafe"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/scrub"
)

// Error structure limitations: transactions whose failures were not told
// apart, and failures that are the load generator's own.
const (
	limitationErrorClassSeriesCut = rca.LimitationErrorStructureCut
	limitationGeneratorFailures   = "generator_limit_failures"
)

// maxErrorCollectorBytes bounds what one archive's error collector holds; over
// it the windows widen, and then the transactions that never failed and the
// least busy give way. A variable so tests can reach it.
var maxErrorCollectorBytes = 64 << 20

// maxErrorSignatureRunes bounds the error text a first failure keeps.
const maxErrorSignatureRunes = 200

// errorCollector counts, per archived interval, what each transaction
// completed and what its failures were, in the single row pass. A run that
// authored no transaction is judged on its actions too, so they are counted
// until an authored transaction appears.
type errorCollector struct {
	rows      rcaRowWindows
	file      string
	automatic map[string]bool
	authored  bool
	entries   map[string]*errorStats
	dropped   map[string]bool
	bytes     int
	// generatorFailures are requests the generator refused or closed to
	// protect itself: no evidence about the system.
	generatorFailures int
	// refused counts, of all requests and of all transactions, those that
	// failed that way.
	refused [2]*errorStats
	// failing are, per VUser, the failed requests its transactions may still
	// name as what failed them.
	failing map[timeAnatomyIdentity][]requestFailure
	// failingBytes is what failing holds.
	failingBytes int
	// peer is the collector of the run this one is compared with
	// (dependencyCollector.peer).
	peer *errorCollector
	// maxPoints bounds each series' points (rowSeriesPoints), set by series.
	maxPoints int
}

// errorStats is one transaction or action, by its series prefix.
type errorStats struct {
	key, node       string
	count, failures int
	bytes           int
	cells           []*errorCell
}

type errorCell struct {
	count  int
	errors []rca.ErrorCount
	first  []rca.FirstFailure
	// success are the durations of what succeeded.
	success latencyHistogram
}

func newErrorCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *errorCollector {
	return &errorCollector{rows: newRCARowWindows(manifest, summaries), file: manifest.TransactionsFile, automatic: automaticIterationTransactions(manifest),
		entries: map[string]*errorStats{}, dropped: map[string]bool{}, failing: map[timeAnatomyIdentity][]requestFailure{},
		refused: [2]*errorStats{{key: refusedRequests, node: rca.NodeAction}, {key: refusedTransactions, node: rca.NodeTransaction}}}
}

// Keys of errorCollector.refused, as the entries' are.
const (
	refusedRequests     = rca.NodeAction + "/" + rca.AllGenerators
	refusedTransactions = rca.NodeTransaction + "/" + rca.AllGenerators
)

func (c *errorCollector) add(tx *TransactionEvent) {
	if tx.ActionName == "" {
		return
	}
	population := eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType)
	class, status := rowFailure(tx.Success, tx.DependencyType, tx.StatusCode, tx.ErrorMessage, tx.TTFBMs > 0 || tx.BytesReceived > 0)
	var cause *requestFailure
	if population == "transaction" {
		if found, ok := c.failedBy(tx); ok && status == 0 && class == engine.ErrorClassOther {
			// One that markers open and close says only that it failed.
			class, status, cause = found.class, found.status, &found
		}
	}
	// A request the generator itself refused or closed is marked interrupted,
	// but it fails its transaction, and both error rates count it: it is a
	// kind of failure of its own, which only load_generator explains.
	limited := class == engine.ErrorClassResourceLimit
	if limited && population == "action" {
		c.generatorFailures++
	}
	if tx.Interrupted && !(limited && population == "action") {
		return
	}
	if class != "" && population == "action" {
		c.keepFailing(tx, class, status)
	}
	window := c.rows.index(tx)
	if window < 0 {
		return
	}
	switch population {
	case "transaction", "action":
		at := 0
		if population == "transaction" {
			at = 1
		}
		c.countRefused(c.refused[at], window, limited)
	}
	switch population {
	case "transaction":
		if !c.authored && !c.automatic[tx.ActionName] {
			c.authored = true
			for key, s := range c.entries {
				if s.node == rca.NodeAction {
					c.drop(key)
				}
			}
			// Actions are not judged beside authored transactions, so
			// nothing was cut.
			clear(c.dropped)
		}
		c.count(rca.NodeTransaction, tx.ActionName, window, tx, class, status)
		if cause != nil {
			if s := c.entry(rca.NodeTransaction, tx.ActionName); s != nil {
				c.failed(s, c.cell(s, window), *cause)
			}
		}
	case "action":
		if !c.authored {
			c.count(rca.NodeAction, tx.ActionName, window, tx, class, status)
		}
		// The request that failed names its transaction.
		if class != "" && tx.SourceTransaction != "" && stepOfTransaction(tx) {
			if s := c.entry(rca.NodeTransaction, tx.SourceTransaction); s != nil {
				c.failed(s, c.cell(s, window), requestFailureOf(tx, class, status, tx.ActionName))
			}
		}
	default:
		return
	}
	if len(c.entries) > 2*rca.MaxErrorTransactions || c.bytes+c.failingBytes > maxErrorCollectorBytes {
		for c.bytes > maxErrorCollectorBytes/4*3 {
			to := c.rows.widen()
			if to == nil {
				break
			}
			c.join(to)
		}
		c.prune(maxErrorCollectorBytes / 4 * 3)
	}
}

// joinErrorCells joins cells by the window each went to, without changing
// them. Each kind of failure keeps its first.
func joinErrorCells(cells []*errorCell, to []int32) []*errorCell {
	if len(cells) == 0 {
		return nil
	}
	out := make([]*errorCell, to[len(cells)-1]+1)
	for i, cell := range cells {
		if cell == nil {
			continue
		}
		into := out[to[i]]
		if into == nil {
			into = &errorCell{}
			out[to[i]] = into
		}
		into.count += cell.count
		into.success = into.success.joined(cell.success)
		for _, e := range cell.errors {
			if at := slices.IndexFunc(into.errors, func(o rca.ErrorCount) bool { return o.Class == e.Class && o.Status == e.Status }); at >= 0 {
				into.errors[at].Count += e.Count
			} else {
				into.errors = append(into.errors, e)
			}
		}
		for _, f := range cell.first {
			if at := slices.IndexFunc(into.first, func(o rca.FirstFailure) bool { return o.Class == f.Class && (o.Action == "") == (f.Action == "") }); at < 0 {
				into.first = append(into.first, f)
			} else if firstFailureBefore(f, into.first[at]) {
				into.first[at] = f
			}
		}
	}
	return out
}

// countRefused counts one result, refused or not.
func (c *errorCollector) countRefused(s *errorStats, window int, refused bool) {
	if s.cells == nil {
		s.cells = make([]*errorCell, len(c.rows.windows))
		c.grow(s, len(s.cells)*int(unsafe.Sizeof(s.cells[0])))
	}
	cell := c.cell(s, window)
	s.count++
	cell.count++
	if !refused {
		return
	}
	s.failures++
	if len(cell.errors) == 0 {
		cell.errors = []rca.ErrorCount{{Class: engine.ErrorClassResourceLimit}}
		c.grow(s, int(unsafe.Sizeof(rca.ErrorCount{})))
	}
	cell.errors[0].Count++
}

// refusals is the share of the requests the load generators' own limits
// refused or closed, over all of them, or none when hardly any were, in this
// run and the one it is compared with: against a run that refused some, none
// is what they are compared with. A run whose rows record that only of
// transactions is counted by those.
func (c *errorCollector) refusals() []rca.Series {
	for i, s := range c.refused {
		if s.failures < rca.ErrorClassMinFailures && (c.peer == nil || c.peer.refused[i].failures < rca.ErrorClassMinFailures) {
			continue
		}
		if s.count == 0 {
			return nil
		}
		c.maxPoints = rowSeriesPoints(1)
		if c.peer != nil {
			c.peer.maxPoints = c.maxPoints
		}
		series, seen := c.measure(s, errorClassMeasure(engine.ErrorClassResourceLimit))
		if !seen {
			return nil
		}
		series.ID = rca.SeriesGenerator + "/" + rca.AllGenerators + "/" + rca.SeriesGeneratorRefusals
		series.Role, series.Measures, series.Nodes = rca.RoleCause, signatures.KindGeneratorPressure, []string{rca.GeneratorsNodeID}
		series.Evidence.Locator = c.file + "#error_class=" + engine.ErrorClassResourceLimit
		return []rca.Series{series}
	}
	return nil
}

// counted is an entry by its key, or nil.
func (c *errorCollector) counted(key string) *errorStats {
	for _, s := range c.refused {
		if s.key == key {
			return s
		}
	}
	return c.entries[key]
}

func (c *errorCollector) join(to []int32) {
	c.bytes = 0
	all := slices.AppendSeq(slices.Clone(c.refused[:]), maps.Values(c.entries))
	for _, s := range all {
		if s.cells == nil {
			continue
		}
		s.cells = joinErrorCells(s.cells, to)
		s.bytes = len(s.cells) * int(unsafe.Sizeof(s.cells[0]))
		for _, cell := range s.cells {
			if cell == nil {
				continue
			}
			s.bytes += int(unsafe.Sizeof(*cell)) + cap(cell.success)*latencyBucketMem + len(cell.errors)*int(unsafe.Sizeof(rca.ErrorCount{}))
			for _, f := range cell.first {
				s.bytes += int(unsafe.Sizeof(f)) + len(f.Signature) + len(f.EventID)
			}
		}
		c.bytes += s.bytes
	}
}

func (c *errorCollector) count(dimension, name string, window int, tx *TransactionEvent, class string, status int) {
	s := c.entry(dimension, name)
	if s == nil {
		return
	}
	cell := c.cell(s, window)
	s.count++
	cell.count++
	if class == "" {
		c.grow(s, cell.success.add(timeAnatomyPos(tx.DurationMs)))
		return
	}
	s.failures++
	if i := slices.IndexFunc(cell.errors, func(e rca.ErrorCount) bool { return e.Class == class && e.Status == status }); i >= 0 {
		cell.errors[i].Count++
	} else {
		cell.errors = append(cell.errors, rca.ErrorCount{Class: class, Status: status, Count: 1})
		c.grow(s, int(unsafe.Sizeof(rca.ErrorCount{})))
	}
	action := ""
	if dimension == rca.NodeAction {
		action = name
	}
	c.failed(s, cell, requestFailureOf(tx, class, status, action))
}

// requestFailure is a failed row: of a request, with its action, or of a
// transaction itself.
type requestFailure struct {
	at, started            time.Time
	class, action, eventID string
	status                 int
	message                string
	iteration              int64
	// covered says a transaction has ended in which another failed first, so
	// that one stands for it in any around that.
	covered bool
}

func (f *requestFailure) bytes() int {
	return int(unsafe.Sizeof(*f)) + len(f.class) + len(f.action) + len(f.eventID) + len(f.message)
}

func requestFailureOf(tx *TransactionEvent, class string, status int, action string) requestFailure {
	return requestFailure{at: tx.Timestamp.UTC().Add(time.Duration(timeAnatomyMsToNs(min(max(timeAnatomyPos(tx.DurationMs), timeAnatomyPos(tx.ElapsedMs)), timeAnatomyMaxSpanMs)))),
		started: tx.Timestamp.UTC(), class: class, action: action, eventID: tx.EventID, status: status, message: tx.ErrorMessage, iteration: tx.Iteration}
}

// failed keeps a window's first failure of each class to complete, of the
// requests and of the transaction itself apart.
func (c *errorCollector) failed(s *errorStats, cell *errorCell, f requestFailure) {
	i := slices.IndexFunc(cell.first, func(kept rca.FirstFailure) bool {
		return kept.Class == f.class && (kept.Action == "") == (f.action == "")
	})
	if i >= 0 {
		if !firstFailureBefore(rca.FirstFailure{At: f.at, Action: f.action, EventID: f.eventID}, cell.first[i]) {
			return
		}
	}
	first := rca.FirstFailure{At: f.at, Class: f.class, StatusCode: f.status, Signature: rcaErrorSignature(f.message), Action: f.action, EventID: timeAnatomyBoundedID(f.eventID), Started: f.started}
	if i >= 0 {
		c.grow(s, len(first.Signature)-len(cell.first[i].Signature))
		cell.first[i] = first
		return
	}
	cell.first = append(cell.first, first)
	c.grow(s, int(unsafe.Sizeof(first))+len(first.Signature)+len(first.EventID))
}

// Bounds of errorCollector.failing: VUsers, failures of each and bytes of
// message; a longer one is kept as its signature. All of it stays within an
// eighth of maxErrorCollectorBytes.
const (
	maxFailingVUsers  = 10_000
	maxFailingOfVUser = 8
	maxFailingMessage = 512
)

// keepFailing remembers a failed request until the transactions it failed
// have ended.
func (c *errorCollector) keepFailing(tx *TransactionEvent, class string, status int) {
	key, quality := timeAnatomyIdentityOf(tx.Group, tx.VUserID, tx.VUserLifetime)
	if quality == timeAnatomyIdentityNone || timeAnatomyRequestExcluded(tx) {
		return
	}
	kept, seen := c.failing[key]
	if n := len(kept); n > 0 && kept[n-1].iteration != tx.Iteration {
		c.failingBytes -= failuresBytes(kept)
		kept = kept[:0]
	}
	if !seen && len(c.failing) >= maxFailingVUsers {
		c.forgetFailing()
	}
	f := requestFailureOf(tx, class, status, tx.ActionName)
	if len(f.message) > maxFailingMessage {
		f.message = rcaErrorSignature(f.message)
	}
	kept = append(kept, f)
	c.failingBytes += f.bytes()
	if len(kept) > maxFailingOfVUser {
		at := leastTelling(kept)
		c.failingBytes -= kept[at].bytes()
		kept = slices.Delete(kept, at, at+1)
	}
	c.failing[key] = kept
	for c.failingBytes > maxErrorCollectorBytes/8 && len(c.failing) > 0 {
		c.forgetFailing()
	}
}

// leastTelling is the failure an open transaction is least likely to have
// failed by, though which are open is not known. It is one that another stands
// for, or else the one that came soonest after the one before it, for between
// those hardly a transaction can have begun. The first is never it.
func leastTelling(kept []requestFailure) int {
	least := 1
	for at := 1; at < len(kept); at++ {
		if kept[at].covered {
			return at
		}
		if kept[at].started.Sub(kept[at-1].started) < kept[least].started.Sub(kept[least-1].started) {
			least = at
		}
	}
	return least
}

func failuresBytes(kept []requestFailure) int {
	bytes := 0
	for i := range kept {
		bytes += kept[i].bytes()
	}
	return bytes
}

// forgetFailing drops the VUsers whose last failure is oldest, half of them.
func (c *errorCollector) forgetFailing() {
	last := make([]time.Time, 0, len(c.failing))
	for _, kept := range c.failing {
		last = append(last, kept[len(kept)-1].at)
	}
	slices.SortFunc(last, time.Time.Compare)
	middle := last[len(last)/2]
	maps.DeleteFunc(c.failing, func(_ timeAnatomyIdentity, kept []requestFailure) bool {
		old := !kept[len(kept)-1].at.After(middle)
		if old {
			c.failingBytes -= failuresBytes(kept)
		}
		return old
	})
}

// failedBy is the first request that failed inside a transaction, which any
// failure of its VUser while it is open fails (noteSourceTransactionResult).
// A transaction's row follows those of its requests. What it held stays, for a
// row says when it began and not whether what is still open began before that: a
// script may set a transaction (lr_set_transaction) that lasted as long as it likes.
func (c *errorCollector) failedBy(tx *TransactionEvent) (requestFailure, bool) {
	key, quality := timeAnatomyIdentityOf(tx.Group, tx.VUserID, tx.VUserLifetime)
	if quality == timeAnatomyIdentityNone || tx.ErrorMessage == engine.SetTransactionFailure {
		return requestFailure{}, false
	}
	kept := c.failing[key]
	i := slices.IndexFunc(kept, func(f requestFailure) bool { return !f.started.Before(tx.Timestamp) })
	if i < 0 {
		return requestFailure{}, false
	}
	for later := i + 1; later < len(kept); later++ {
		kept[later].covered = true
	}
	return kept[i], true
}

// rowFailure is a failed row's class and the HTTP status it was answered with, 0
// for none. A transaction often carries only the message of the request that
// failed, with its status in it. answered says that something was received.
func rowFailure(success bool, dependency string, recorded int, message string, answered bool) (string, int) {
	if success {
		return "", 0
	}
	status := 0
	if httpStatusRow(dependency) {
		status = errorStatusCode(recorded, message)
		if recorded == http.StatusBadRequest && !answered && neverSent(dependency, message) {
			status = 0
		}
	}
	return engine.ClassifyError(status, message, false), status
}

// neverSent reports whether a request recorded with 400 that received nothing
// was refused before it was sent: the HTTP adapter records that status, and why,
// of one it cannot build.
func neverSent(dependency, message string) bool {
	switch strings.ToLower(strings.TrimSpace(dependency)) {
	case "http", "https", "http1", "http2", "http3", "soap":
		return message != "" && errorStatusCode(0, message) == 0
	}
	return false
}

// httpStatusRow reports whether the status of a row to such a dependency is an
// HTTP one. Adapters of other protocols record 500 for whatever failed, and gRPC
// its own codes. A browser's actions and the transactions markers close name no
// protocol.
func httpStatusRow(dependency string) bool {
	switch strings.ToLower(strings.TrimSpace(dependency)) {
	case "", "http", "https", "http1", "http2", "http3", "soap", "java_http", "websocket", "ws", "wss", rca.DependencyBrowser:
		return true
	}
	return false
}

// firstFailureBefore reports whether a completed before b.
func firstFailureBefore(a, b rca.FirstFailure) bool {
	return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.EventID, b.EventID)) < 0
}

// rcaErrorSignature is error text fit to publish, to agents too: without
// invisible characters, email addresses and the names observers sign in with, scrubbed again with the rules for bare tokens the
// archive leaves out, and with its numbers and IDs replaced.
func rcaErrorSignature(message string) string {
	text := observerName.ReplaceAllString(stripAgentUnsafeRunes(strings.ToValidUTF8(message, "\uFFFD"), true), "$1(<user>)$2")
	text = emailAddress.ReplaceAllString(text, "<email>")
	return truncateRunes(normalizeArchiveErrorSignature(scrub.Value(text, scrub.Policy{})), maxErrorSignatureRunes)
}

var (
	// An address in a URL has its @ encoded.
	emailAddress = regexp.MustCompile(`[\w.!%+-]+(?:@|%40)[\w-]+(?:\.[\w-]+)+`)
	// observerName is how the engine names a browser observer.
	observerName = regexp.MustCompile(`(\bobserver \d+ )\([^\n]*?\)(\s|:|$)`)
)

// entry is a transaction's or action's counts, or nil once they gave way.
func (c *errorCollector) entry(dimension, name string) *errorStats {
	key := dimension + "/" + name
	s := c.entries[key]
	// What a dropped one had counted is gone, so none may return; past the
	// ones that can be remembered, no new one starts.
	if s == nil && !c.dropped[key] && len(c.dropped) < maxDroppedSteps {
		s = &errorStats{key: key, node: dimension, cells: make([]*errorCell, len(c.rows.windows))}
		c.entries[key] = s
		c.grow(s, len(s.cells)*int(unsafe.Sizeof(s.cells[0])))
	}
	return s
}

func (c *errorCollector) cell(s *errorStats, window int) *errorCell {
	if s.cells[window] == nil {
		s.cells[window] = &errorCell{}
		c.grow(s, int(unsafe.Sizeof(errorCell{})))
	}
	return s.cells[window]
}

func (c *errorCollector) grow(s *errorStats, bytes int) {
	s.bytes += bytes
	c.bytes += bytes
}

func (c *errorCollector) drop(key string) {
	c.bytes -= c.entries[key].bytes
	c.dropped[key] = true
	delete(c.entries, key)
}

// prune keeps the entries that failed and then the busiest, within
// MaxErrorTransactions and bytes.
func (c *errorCollector) prune(bytes int) {
	ordered := c.ranked()
	for i := len(ordered) - 1; i > 0 && (i >= rca.MaxErrorTransactions || c.bytes > bytes); i-- {
		c.drop(ordered[i].key)
	}
}

// ranked lists the entries: those that failed first, then the busiest.
func (c *errorCollector) ranked() []*errorStats {
	out := make([]*errorStats, 0, len(c.entries))
	for _, s := range c.entries {
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b *errorStats) int {
		return cmp.Or(cmp.Compare(min(b.failures, 1), min(a.failures, 1)), cmp.Compare(b.count, a.count), cmp.Compare(a.key, b.key))
	})
	return out
}

// finish drops what only a failing request named, and what is over the bound.
func (c *errorCollector) finish() {
	for key, s := range c.entries {
		if s.count == 0 {
			c.bytes -= s.bytes
			delete(c.entries, key)
		}
	}
	// No row is left to fail by them.
	clear(c.failing)
	c.failingBytes = 0
	c.prune(maxErrorCollectorBytes)
}

// evidence is what the engine describes failures with, or nil when nothing
// was counted.
func (c *errorCollector) evidence() *rca.ErrorEvidence {
	c.finish()
	if len(c.entries) == 0 {
		return nil
	}
	out := &rca.ErrorEvidence{Windows: c.rows.stepWindows()}
	for _, s := range c.ranked() {
		series := rca.ErrorSeries{ID: s.key, SuccessP95: s.successP95}
		for i, cell := range s.cells {
			if cell != nil {
				series.Cells = append(series.Cells, rca.ErrorCell{Window: i, Count: cell.count, Errors: cell.errors, First: cell.first})
			}
		}
		out.Series = append(out.Series, series)
	}
	return out
}

// successP95 is the p95 of the successes in the marked windows.
func (s *errorStats) successP95(in []bool) (float64, int) {
	var marked []*latencyHistogram
	for i, cell := range s.cells {
		if cell != nil && i < len(in) && in[i] {
			marked = append(marked, &cell.success)
		}
	}
	merged := joinedHistogram(marked)
	return merged.quantile(.95), merged.total()
}

// errorMeasure is one series a transaction or action that failed gives. count
// is how many instances a window's value rests on, of which it takes
// rca.SuccessMinInstances. failed is set for a kind of failure's rate.
type errorMeasure struct {
	suffix, kind, unit string
	count              func(*errorCell) int
	value              func(*errorCell) float64
	failed             bool
}

var successMeasure = errorMeasure{"success_p95_ms", rca.SeriesLatency, "ms", func(cell *errorCell) int { return cell.success.total() }, func(cell *errorCell) float64 { return cell.success.quantile(.95) }, false}

func errorClassMeasure(class string) errorMeasure {
	failed := func(cell *errorCell) int {
		n := 0
		for _, e := range cell.errors {
			if e.Class == class {
				n += e.Count
			}
		}
		return n
	}
	return errorMeasure{"errors/" + class, rca.SeriesErrorRate, "%", func(cell *errorCell) int { return cell.count },
		func(cell *errorCell) float64 { return float64(failed(cell)) / float64(max(cell.count, 1)) * 100 }, true}
}

// measures are the series an entry gives, none when it never failed: each
// kind of failure's rate and the p95 of its successes.
func (s *errorStats) measures() []errorMeasure {
	if s.failures == 0 {
		return nil
	}
	totals, succeeded := map[string]int{}, 0
	for _, cell := range s.cells {
		if cell != nil {
			succeeded += cell.success.total()
			for _, e := range cell.errors {
				totals[e.Class] += e.Count
			}
		}
	}
	var out []errorMeasure
	for _, class := range slices.Sorted(maps.Keys(totals)) {
		if totals[class] >= rca.ErrorClassMinFailures {
			out = append(out, errorClassMeasure(class))
		}
	}
	if succeeded >= rca.SuccessMinInstances {
		out = append(out, successMeasure)
	}
	return out
}

// boundPoints shares the points the collector's series may have between them.
func (c *errorCollector) boundPoints() {
	n := 0
	for _, s := range c.entries {
		if s.count > 0 {
			n += len(s.measures())
		}
	}
	c.maxPoints = rowSeriesPoints(n)
}

// series are, for each transaction that failed, the rate of each kind of
// failure over everything completed and the p95 of its successes, all detail.
func (c *errorCollector) series() ([]rca.Series, []rca.Limitation) {
	c.finish()
	c.boundPoints()
	if c.peer != nil {
		c.peer.finish()
		c.peer.boundPoints()
	}
	var out []rca.Series
	for _, s := range c.ranked() {
		for _, m := range s.measures() {
			if series, seen := c.measure(s, m); seen {
				out = append(out, series)
			}
		}
	}
	var limitations []rca.Limitation
	if n := len(c.dropped); n > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationErrorClassSeriesCut, Detail: fmt.Sprintf("the failures of %d transactions, the least busy or without any when they gave way, were not told apart", n)})
	}
	if c.rows.width > c.rows.base {
		limitations = append(limitations, rca.Limitation{Code: limitationRowWindowsWidened, Detail: fmt.Sprintf("kinds of failure were counted on windows of %s instead of %s, to stay within the collector's memory bound", c.rows.width, c.rows.base)})
	}
	if c.generatorFailures > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationGeneratorFailures, Detail: fmt.Sprintf("the load generator refused or closed %d requests to protect itself; the failures they caused say nothing about the system, and are evidence for load_generator", c.generatorFailures)})
	}
	return out, limitations
}

// first is the window of an entry's first result.
func (s *errorStats) first() int {
	return max(slices.IndexFunc(s.cells, func(cell *errorCell) bool { return cell != nil && cell.count > 0 }), 0)
}

// needsOf is how wide an entry's windows must be to hold enough of what a
// measure counts: for a rate, enough to pool.
func (c *errorCollector) needsOf(s *errorStats, m errorMeasure) rowNeeds {
	first := s.first()
	counts := make([]int, len(s.cells)-first)
	for i, cell := range s.cells[first:] {
		if cell != nil {
			counts[i] = m.count(cell)
		}
	}
	pool := 0
	if m.failed {
		pool = rca.RatePoolRequests
	}
	return c.rows.needs(first, counts, rca.SuccessMinInstances, pool, c.maxPoints)
}

// measure builds one series of a transaction or action, on windows wide
// enough for what it counts, from its first result, and whether any window
// had a value.
func (c *errorCollector) measure(s *errorStats, m errorMeasure) (rca.Series, bool) {
	name := s.key[len(s.node)+1:]
	node := rca.TransactionNodeID(name)
	if s.node == rca.NodeAction {
		node = rca.ActionNodeID(name)
	}
	var theirs *rowNeeds
	if c.peer != nil {
		if other := c.peer.counted(s.key); other != nil && other.count > 0 {
			needs := c.peer.needsOf(other, m)
			theirs = &needs
		}
	}
	grid, first := c.needsOf(s, m).agree(theirs), s.first()
	windows, to := c.rows.join(first, grid)
	cells := s.cells[first:]
	if len(windows) < len(to) {
		cells = joinErrorCells(cells, to)
	}
	out := rca.Series{ID: s.key + "/" + m.suffix, Kind: m.kind, Unit: m.unit, Observation: rca.ObservationInterval, Role: rca.RoleDetail, Nodes: []string{node},
		Bucket: grid.widest, Widths: c.rows.levelWidths(grid),
		Evidence: rca.EvidenceRef{Kind: "archive_row", Locator: c.file + "#" + s.node + "=" + name}}
	seen := false
	for _, cell := range cells {
		if cell == nil {
			continue
		}
		seen = seen || m.count(cell) >= rca.SuccessMinInstances
	}
	if !seen {
		return out, false
	}
	if m.failed {
		out.Dispersion = 100
	}
	out.Points = make([]rca.SeriesPoint, 0, len(cells))
	for i, cell := range cells {
		point := rca.SeriesPoint{At: windows[i].start}
		if cell != nil && m.count(cell) >= rca.SuccessMinInstances {
			point.Value, point.Valid = m.value(cell), true
			if m.failed {
				point.Count = int32(m.count(cell))
			}
		}
		out.Points = append(out.Points, point)
	}
	return out, true
}
