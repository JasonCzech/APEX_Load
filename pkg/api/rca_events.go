package api

import (
	"cmp"
	"context"
	"fmt"
	"hash/fnv"
	"maps"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/elastic"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Provider event limitations.
const (
	limitationProviderEventsCut   = "provider_events_cut"
	limitationProviderEventSample = "provider_event_sampled"
)

// Kinds of provider event, the last segment of an event series' ID, in the
// order the series cap keeps them.
const (
	eventProblem      = "problem"
	eventAlert        = "alert"
	eventTargetDown   = "target_down"
	eventDeployment   = "deployment"
	eventEviction     = "eviction"
	eventNode         = "node_condition"
	eventChange       = "change_event"
	eventOther        = "event"
	eventErrorLog     = "error_log"
	eventAlertPending = "alert_pending"
)

var eventKindOrder = []string{eventProblem, eventAlert, eventTargetDown, eventNode, eventEviction, eventDeployment, eventChange, eventOther, eventErrorLog, eventAlertPending}

// Bounds on reading a run's diagnostics; variables so tests can reach them.
var (
	// maxEventLogCells bounds the (entity, bucket) counts of error logs, and
	// maxEventLogEntities the entities counted.
	maxEventLogCells    = 200_000
	maxEventLogEntities = 1000
	// maxEventLogsSeen bounds the log IDs remembered so that one two sources
	// recorded counts once.
	maxEventLogsSeen = 500_000
)

const (
	maxEventTitleRunes = 160
	maxEventLinkBytes  = 1024
	maxEventLabelRunes = 80
	// maxAlikeLogs bounds the logs of one content each is compared with.
	maxAlikeLogs = 1000
)

// eventEntity is what an event is about: the graph nodes of the entities it
// names, and how its series names them.
type eventEntity struct {
	source, label string
	nodes         []string
	// also are the other sources that watched one of its events.
	also []string
}

// seenEvent is a rare event as one source had it.
type seenEvent struct {
	source string
	starts []time.Time
	entity *eventEntity
}

// eventStart is one rare event at the time it began.
type eventStart struct {
	entity *eventEntity
	kind   string
	record rca.SeriesEventRecord
	// earlier says it was read only to tell whether later ones are usual.
	earlier bool
}

type eventCell struct {
	count int32
	first *rca.SeriesEventRecord
}

type eventLogs struct {
	entity *eventEntity
	cells  map[int]*eventCell
	total  int
}

// providerEvents are a run's provider diagnostics read as events: what each
// says happened, on what, and when it began. Error logs are counted per
// bucket as they are read, and the rest kept, each within its bound.
type providerEvents struct {
	file      string
	levels    []rca.LoadLevel
	from, to  time.Time
	bucket    time.Duration
	providers map[string]string
	// connections are the sources' connections, by source.
	connections map[string]string
	observe     func(analysis.MetricPoint)

	rare  []eventStart
	seen  map[string][]*seenEvent
	known int
	logs  map[string]*eventLogs
	cells int
	refs  int
	ids   map[uint64]bool
	// alike are the different logs of the same content that no document ID
	// tells apart, alikeLogs of them in all.
	alike     map[uint64][]*alikeLog
	alikeLogs int

	// entities are the series' entities by key.
	entities map[string]*eventEntity
	// bindings are the dependencies the sources were bound to.
	bindings map[string]string

	// earlier says that what is added is from before the times an enrichment
	// asked about.
	earlier bool

	read, used, outside, undated, repeated int
	cutRare, cutLogs                       int
	sampled                                []string
}

func newProviderEvents(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord, levels []rca.LoadLevel, observe func(analysis.MetricPoint)) *providerEvents {
	e := &providerEvents{file: manifest.MonitorDiagnosticsFile, levels: levels, bucket: rca.EventMinBucket, providers: map[string]string{}, connections: map[string]string{}, observe: observe,
		seen: map[string][]*seenEvent{}, logs: map[string]*eventLogs{}, ids: map[uint64]bool{}, alike: map[uint64][]*alikeLog{}, entities: map[string]*eventEntity{}}
	for _, c := range manifest.MonitorCoverage {
		e.providers[c.SourceID] = coverageProvider(c)
		e.connections[c.SourceID] = c.ConnectionID
		if eventsSampled(c) {
			name := printableSource(c.SourceID)
			if unread := unreadNamespaces(c); len(unread) > 0 {
				name += " (namespaces not read in full: " + nameSources(unread) + ")"
			} else if unread := unreadEventReads(c); len(unread) > 0 {
				name += " (not read in full: " + nameSources(unread) + ")"
			}
			e.sampled = append(e.sampled, name)
		}
	}
	if len(levels) == 0 {
		return e
	}
	e.from, e.to = levels[0].Start.Add(-rca.EventLead), levels[len(levels)-1].End
	if windows := archiveIntervalWindows(summaries); len(windows) > 0 {
		e.bucket = max(e.bucket, windows[0].end.Sub(windows[0].start))
	}
	// With the most series there may be, their points stay within the bound
	// the run's own row series have.
	if limit := dependencySeriesPoints(rca.MaxEventSeries); e.to.Sub(e.from) > time.Duration(limit)*e.bucket {
		e.bucket = (e.to.Sub(e.from)/time.Duration(limit) + time.Second).Truncate(time.Second)
	}
	return e
}

// eventsSampled reports whether a source's diagnostics are known to be only
// part of what it recorded.
func eventsSampled(c RunMonitorCoverage) bool {
	for key, coverage := range c.ProviderCoverage {
		if coverage.Truncated && (coverage.Evidence > 0 || key == "retention" && (c.Pack == monitorprovider.PackKubernetes || coverage.Reason == storage.RetentionReasonEvidence) || key == "archive" || key == "alerts" || key == "targets") {
			return true
		}
		if (key == "alerts_polling" || key == "targets_polling") && coverage.Status != "complete" {
			return true
		}
	}
	return len(unreadNamespaces(c)) > 0 || len(unreadEventReads(c)) > 0
}

// unreadEventReads names what a source was asked for that holds events and was
// at the end neither read whole nor empty. A read that is only sometimes refused
// is judged by its last answer, for which those before it are read again.
func unreadEventReads(c RunMonitorCoverage) []string {
	s := guidanceSource{RunMonitorCoverage: c, events: eventsAskedFor(c)}
	i := slices.IndexFunc(guidancePacks, func(p guidancePack) bool { return p.pack == c.Pack })
	if i < 0 || c.Pack == monitorprovider.PackKubernetes {
		return nil // unreadNamespaces.
	}
	s.guidancePack = guidancePacks[i]
	reads := s.eventReads(signatures.KindProviderEvent)
	if c.Elastic != nil {
		reads = elasticEventReads(c)
	}
	var out []string
	for _, key := range reads {
		switch status := c.ProviderCoverage[key].Status; status {
		case "", "complete", "no_data", "empty":
		default:
			if !s.polled(key) {
				name := key
				if c.Elastic != nil {
					name = "a log query"
				}
				if name = printableSource(name); !slices.Contains(out, name) {
					out = append(out, name)
				}
			}
		}
	}
	if len(out) == 0 {
		for _, key := range wholePollReads {
			if _, is := s.failed(key); is && s.events[signatures.KindProviderEvent] && !s.recovered(c.ProviderCoverage[key], reads) {
				return []string{"the last polls"}
			}
		}
	}
	return out
}

// elasticEventReads are the coverage keys of an Elastic source's log and error
// queries. The archive names each query by an ID that does not say what it read,
// so one the operator wrote is known only where none of those reads a metric.
func elasticEventReads(c RunMonitorCoverage) []string {
	ids := func(selection elastic.Selection) map[string]bool {
		out := map[string]bool{}
		for _, d := range elastic.QuerySignalDefinitions(selection) {
			out[d.QueryID] = true
		}
		return out
	}
	of := func(signal string) bool { return slices.Contains(c.Elastic.Signals, signal) }
	events := ids(elastic.Selection{Logs: of("log"), Errors: of("error")})
	others := ids(elastic.Selection{Metrics: c.Elastic.Metrics, Traces: true, Transactions: true, ClusterHealth: true, KibanaHealth: true, LogstashHealth: true})
	written := false
	for _, q := range c.Elastic.Queries {
		if q.Signal != "log" && q.Signal != "error" {
			written = false
			break
		}
		written = true
	}
	var out []string
	for _, key := range slices.Sorted(maps.Keys(c.ProviderCoverage)) {
		if events[key] || written && !others[key] && key != "retention" && key != "archive" && !slices.Contains(wholePollReads, key) {
			out = append(out, key)
		}
	}
	return out
}

// unreadNamespaces are the namespaces of a kubernetes source whose events were
// read in part or not at all, whatever was kept of them.
func unreadNamespaces(c RunMonitorCoverage) []string {
	if c.Pack != monitorprovider.PackKubernetes {
		return nil
	}
	var out []string
	for _, key := range slices.Sorted(maps.Keys(c.ProviderCoverage)) {
		if namespace, ok := strings.CutPrefix(key, kubernetesCoveragePrefix); ok && (c.ProviderCoverage[key].Truncated || c.ProviderCoverage[key].Status != "complete") {
			out = append(out, printableSource(namespace))
		}
	}
	return out
}

// readProviderEvents reads the run's archived diagnostics as events, or nil
// when it archived none or has no steady level to judge them in. An archive
// that cannot be read is a limitation; only cancellation fails.
func readProviderEvents(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest, summaries []IntervalSummaryRecord, levels []rca.LoadLevel, observe func(analysis.MetricPoint)) (*providerEvents, []rca.Limitation, error) {
	if strings.TrimSpace(manifest.MonitorDiagnosticsFile) == "" {
		return nil, nil, nil
	}
	e := newProviderEvents(manifest, summaries, levels, observe)
	if len(levels) == 0 {
		return e, nil, nil
	}
	err := forEachArchiveRecordContext(ctx, record, func(m *RunArchiveManifest) string { return m.MonitorDiagnosticsFile }, func(row *RunMonitorDiagnostic) error {
		e.add(row.SourceID, row.Diagnostic)
		return ctx.Err()
	})
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if err != nil {
		//nolint:nilerr // unreadable diagnostics are reported as a limitation; the analysis goes on.
		return e, []rca.Limitation{{Code: limitationDetectionEvidenceUnreadable, Detail: "the monitor diagnostics could not be read: " + err.Error()}}, nil
	}
	return e, nil, nil
}

func (e *providerEvents) inRange(at time.Time) bool { return !at.Before(e.from) && at.Before(e.to) }

// add reads one diagnostic.
func (e *providerEvents) add(source string, d monitorprovider.Diagnostic) {
	e.read++
	provider := firstNonEmpty(d.Provider, e.providers[source])
	switch d.Kind {
	case "log", "error":
		if d.Kind == "error" || eventErrorLevel(d) {
			e.addLog(source, provider, d)
		}
	case "problem":
		e.addRare(source, provider, d, eventProblem, d.TimestampUTC)
	case "event":
		e.addRare(source, provider, d, providerEventKind(provider, d.Properties["event_type"]), d.TimestampUTC)
	case "alert":
		starts := eventFaultStarts(d)
		if active, err := time.Parse(time.RFC3339Nano, d.Properties["active_at"]); err == nil && len(starts) == 0 {
			// Only its latest state is known.
			if d.Status == "firing" {
				starts = append(starts, active)
			} else if d.Status == "pending" {
				e.addRare(source, provider, d, eventAlertPending, active)
				return
			}
		}
		if len(starts) == 0 && d.Status == "no_longer_observed" && d.Properties[diagnosticFaultCount] == "" {
			e.undated++
		}
		e.addRare(source, provider, d, eventAlert, starts...)
	case "target":
		starts := eventFaultStarts(d)
		first, err := time.Parse(time.RFC3339Nano, d.Properties["first_observed_utc"])
		if known := len(starts) > 0 && err == nil && starts[0].Equal(first); known || len(starts) == 0 && d.Status == "down" {
			// It was down when it was first looked at, so it may have been
			// since long before.
			e.undated++
			if known {
				starts = starts[1:]
				d.Properties = maps.Clone(d.Properties)
				if count, err := strconv.Atoi(d.Properties[diagnosticFaultCount]); err == nil {
					d.Properties[diagnosticFaultCount] = strconv.Itoa(count - 1)
				}
			}
		}
		e.addRare(source, provider, d, eventTargetDown, starts...)
	}
}

// eventFaultStarts are when an archived alert fired or target went down
// (projectPrometheusDiagnostic); older archives have none.
func eventFaultStarts(d monitorprovider.Diagnostic) []time.Time {
	var out []time.Time
	for _, value := range strings.Split(d.Properties[diagnosticFaultStarts], ",") {
		if at, err := time.Parse(time.RFC3339Nano, value); err == nil {
			out = append(out, at)
		}
	}
	return out
}

// providerEventKind is the kind of a provider's event. Kubernetes' types are
// this repository's own (kubernetesReasons).
func providerEventKind(provider, eventType string) string {
	if provider == monitorprovider.ProviderKubernetes {
		switch eventType {
		case kubernetesEviction:
			return eventEviction
		case kubernetesNodeCondition:
			return eventNode
		}
	}
	return eventChangeKind(eventType)
}

// eventChangeKind tells a provider event about a deployment, and one about
// another change (a configuration change, a restart), from one about anything
// else.
func eventChangeKind(eventType string) string {
	kind := strings.ToUpper(eventType)
	for _, word := range []string{"DEPLOY", "ROLLOUT", "ROLLBACK"} {
		if strings.Contains(kind, word) {
			return eventDeployment
		}
	}
	for _, word := range []string{"CONFIG", "CHANGE", "RESTART", "UPDATE", "UPGRADE", "SCAL"} {
		if strings.Contains(kind, word) {
			return eventChange
		}
	}
	return eventOther
}

func eventErrorLevel(d monitorprovider.Diagnostic) bool {
	level := d.Status
	if d.Log != nil {
		level = firstNonEmpty(d.Log.Level, level)
	}
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "error", "err", "fatal", "critical", "crit", "severe", "emergency", "emerg", "alert", "panic":
		return true
	}
	return false
}

// entity is what a diagnostic is about. An alert's name and a trace ID are
// not entities. primary, for logs, is the first of them alone, so that one
// service's logs stay one series whichever host wrote them. It is nil past the
// entities that can be remembered.
func (e *providerEvents) entity(source, provider string, d monitorprovider.Diagnostic, primary bool) *eventEntity {
	ids := map[string]string{}
	for key, value := range d.EntityIDs {
		if value = strings.TrimSpace(value); value != "" && key != "alertname" && key != "trace_id" {
			ids[key] = value
		}
	}
	if d.Service != "" && ids["service"] == "" {
		ids["service"] = d.Service
	}
	dimensions := map[string]string{}
	attribute := func(key, value string) {
		if name := strings.ToLower(key); value != "" && (rca.PlaceDimensions[name] != "" || rca.ScopeDimensions[name] != "") {
			dimensions[key] = value
		}
	}
	for key, value := range ids {
		attribute(key, value)
	}
	if provider == monitorprovider.ProviderKubernetes {
		for key, value := range d.Properties {
			attribute(key, value)
		}
	}
	if d.Service != "" {
		attribute("service.name", d.Service)
	}
	if d.Log != nil {
		for key, value := range d.Log.Attributes {
			if value.Kind == "string" {
				attribute(key, value.StringValue)
			}
		}
	}
	keys := slices.SortedFunc(maps.Keys(ids), func(a, b string) int {
		service := func(k string) bool { return strings.Contains(strings.ToLower(k), "service") }
		if service(a) != service(b) {
			if service(a) {
				return -1
			}
			return 1
		}
		return cmp.Compare(a, b)
	})
	var names []string
	for _, key := range keys {
		if !slices.Contains(names, ids[key]) {
			names = append(names, ids[key])
		}
	}
	if len(names) == 0 {
		for _, key := range slices.Sorted(maps.Keys(dimensions)) {
			if rca.PlaceDimensions[strings.ToLower(key)] != rca.PlaceNamespace {
				names = append(names, dimensions[key])
			}
		}
	}
	key := strings.Join(names, "\x00")
	label := "unattributed"
	if len(names) > 0 {
		if primary {
			key = names[0]
		}
		label = truncateRunes(stripAgentUnsafeRunes(strings.ToValidUTF8(names[0], "\uFFFD"), true), maxEventLabelRunes)
		if !primary && len(names) > 1 {
			label += fmt.Sprintf(" and %d more", len(names)-1)
		}
	}
	point := analysis.MetricPoint{Source: source, Dimensions: dimensions, Provider: &analysis.ProviderMeasurement{Name: provider, EntityIDs: ids}}
	key = source + "\x00" + key
	entity := e.entities[key]
	if entity == nil {
		if len(e.entities) >= rca.MaxEventRecords+maxEventLogEntities {
			return nil
		}
		entity = &eventEntity{source: source, label: label}
		e.entities[key] = entity
	}
	before := len(entity.nodes)
	if entity.nodes = addSeriesNodes(entity.nodes, pointNodes(point)); len(entity.nodes) > before && e.observe != nil {
		e.observe(point)
	}
	return entity
}

// reference cites one event: where it was archived, its title fit to publish
// and the provider's page about it.
func (e *providerEvents) reference(source string, d monitorprovider.Diagnostic) rca.EvidenceRef {
	title := d.Summary
	if title == "" && d.Log != nil {
		title = d.Log.Message
	}
	if title == "" {
		title = d.Kind + " " + firstNonEmpty(d.Properties["event_type"], d.Status)
	}
	locator := e.file + "#id=" + url.QueryEscape(d.ID)
	return rca.EvidenceRef{ID: "event-" + sha256BytesHex([]byte(source + "\x00" + d.ID))[:16], Kind: rca.EvidenceProviderEvent, Locator: locator,
		Source: printableSource(source), Title: eventTitle(title), Link: eventLink(d.DeepLink)}
}

// eventLogIdentity is what one source's log is known by. An ID made without a
// document (Grail's, of the query, time and text) is the same for what
// different entities or environments logged; repeatedContent finds which of
// those are one.
func eventLogIdentity(source string, d monitorprovider.Diagnostic) string {
	if d.DocumentID != "" {
		return "document\x00" + d.DocumentID
	}
	parts := []string{"id", source, d.ID}
	for _, key := range slices.Sorted(maps.Keys(d.EntityIDs)) {
		parts = append(parts, key, d.EntityIDs[key])
	}
	return strings.Join(parts, "\x00")
}

// eventTitle is a title anyone may have written, fit to publish: one line,
// without invisible characters or bare tokens, and bounded.
func eventTitle(title string) string {
	title = strings.Join(strings.Fields(stripAgentUnsafeRunes(strings.ToValidUTF8(title, "\uFFFD"), true)), " ")
	return truncateRunes(scrub.Value(title, scrub.Policy{}), maxEventTitleRunes)
}

// eventLink is a provider's link when it is a plain web address.
func eventLink(link string) string {
	if link == "" || len(link) > maxEventLinkBytes {
		return ""
	}
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

// eventKey is what an event is known by, whichever source or query read it.
func eventKey(provider string, d monitorprovider.Diagnostic) string {
	id := d.ID
	if d.Kind == "event" && d.Backend == "grail" {
		// Grail's ID is of the query too; the event's own is what it shows.
		id = firstNonEmpty(d.Properties["display_id"], id)
	}
	return provider + "\x00" + d.Kind + "\x00" + id
}

// unseen leaves out the starts that were counted already, and says whether
// another source had one: what it watched is then this source's too. The ID of an
// alert or a target is of its labels alone, which two environments can share, so
// it is the same one only when both sources read it over one connection and it
// began at the same time: an alert's own, and a target's as closely as two polls
// tell.
func (e *providerEvents) unseen(source, provider string, d monitorprovider.Diagnostic, starts []time.Time) (left []time.Time, elsewhere bool) {
	left = slices.Clone(starts)
	for _, other := range e.seen[eventKey(provider, d)] {
		if other.source == source {
			return nil, false
		}
		if (d.Kind == "alert" || d.Kind == "target") && e.connections[other.source] != e.connections[source] {
			continue
		}
		before := len(left)
		left = slices.DeleteFunc(left, func(at time.Time) bool {
			switch d.Kind {
			case "alert":
				return slices.ContainsFunc(other.starts, at.Equal)
			case "target":
				return slices.ContainsFunc(other.starts, func(o time.Time) bool { return at.Sub(o).Abs() <= rca.EventPollUncertainty })
			}
			return true
		})
		if len(left) == before {
			continue
		}
		elsewhere = true
		if other.entity != nil && !slices.Contains(other.entity.also, source) {
			other.entity.also = append(other.entity.also, source)
		}
	}
	return left, elsewhere
}

func (e *providerEvents) addRare(source, provider string, d monitorprovider.Diagnostic, kind string, starts ...time.Time) {
	if len(starts) == 0 {
		return
	}
	// Counted once however many sources watched the same environment.
	starts, elsewhere := e.unseen(source, provider, d, starts)
	if len(starts) == 0 {
		e.repeated++
		return
	}
	this := &seenEvent{source: source, starts: starts}
	if e.known < 10*rca.MaxEventRecords {
		key := eventKey(provider, d)
		e.seen[key] = append(e.seen[key], this)
		e.known++
	}
	if count, err := strconv.Atoi(d.Properties[diagnosticFaultCount]); err == nil && !elsewhere && count > len(starts) {
		e.cutRare += count - len(starts)
	}
	for _, at := range starts {
		if !e.inRange(at) && !(e.earlier && at.Before(e.from)) {
			e.outside++
			continue
		}
		entity := e.entity(source, provider, d, false)
		if entity == nil {
			e.cutRare++
			continue
		}
		this.entity = entity
		e.rare = append(e.rare, eventStart{entity: entity, kind: kind, earlier: e.earlier, record: rca.SeriesEventRecord{At: at.UTC(), Ref: e.reference(source, d)}})
	}
	if len(e.rare) >= 2*rca.MaxEventRecords {
		e.boundRare()
	}
}

// boundRare keeps the events of the kinds that say most, and of one kind the
// earliest.
func (e *providerEvents) boundRare() {
	slices.SortStableFunc(e.rare, func(a, b eventStart) int {
		return cmp.Or(cmp.Compare(slices.Index(eventKindOrder, a.kind), slices.Index(eventKindOrder, b.kind)), a.record.At.Compare(b.record.At), cmp.Compare(a.record.Ref.ID, b.record.Ref.ID))
	})
	if cut := len(e.rare) - rca.MaxEventRecords; cut > 0 {
		e.cutRare += cut
		e.rare = slices.Clip(e.rare[:rca.MaxEventRecords])
	}
}

// redactedDocumentPrefix marks an Elastic document ID that was withheld; what
// follows it differs between the queries that matched the document.
const redactedDocumentPrefix = "redacted:"

func eventHash(parts ...string) uint64 {
	hash := fnv.New64a()
	hash.Write([]byte(strings.Join(parts, "\x00")))
	return hash.Sum64()
}

// alikeLog is one of the logs that read the same at the same instant: the
// entities the queries that returned it gave it, and which those were.
type alikeLog struct {
	source  string
	ids     map[string]string
	queries []string
}

// same reports whether another query's log may be this one. Queries name
// different entities of one log, but not different ones of a kind. What two
// sources recorded is one log only when a trace, or an entity ID that is
// Dynatrace's own, says so: they may watch different environments.
func (l *alikeLog) same(source, trace string, ids map[string]string) bool {
	known := l.source == source || trace != ""
	for key, value := range ids {
		if other, has := l.ids[key]; has && other != value {
			return false
		} else if has && strings.HasPrefix(key, "dt.") {
			known = true
		}
	}
	return known
}

// repeatedContent reports whether a log no document ID identifies is one that
// another query returned too: of what reads the same at the same instant, on
// the same entities, there are as many as the query that returned most of them
// has.
func (e *providerEvents) repeatedContent(source, provider, label string, d monitorprovider.Diagnostic) bool {
	message := d.Summary
	if message == "" && d.Log != nil {
		message = d.Log.Message
	}
	trace, span := firstNonEmpty(d.Properties["trace_id"], d.EntityIDs["trace_id"]), d.Properties["span_id"]
	content := eventHash(provider, d.Index, label, d.TimestampUTC.UTC().Format(time.RFC3339Nano), trace, span, message)
	query := source + "\x00" + firstNonEmpty(d.QueryID, d.Properties["query_name"])
	for _, l := range e.alike[content] {
		if !slices.Contains(l.queries, query) && l.same(source, trace, d.EntityIDs) {
			l.queries = append(l.queries, query)
			merged := maps.Clone(d.EntityIDs)
			if merged == nil {
				return true
			}
			maps.Copy(merged, l.ids)
			l.ids = merged
			return true
		}
	}
	if e.alikeLogs < maxEventLogsSeen && len(e.alike[content]) < maxAlikeLogs {
		e.alikeLogs++
		e.alike[content] = append(e.alike[content], &alikeLog{source: source, ids: d.EntityIDs, queries: []string{query}})
	}
	return false
}

func (e *providerEvents) addLog(source, provider string, d monitorprovider.Diagnostic) {
	if !e.inRange(d.TimestampUTC) {
		e.outside++
		return
	}
	// Two of a source's queries can match one document, under IDs of their own.
	if id := eventHash(provider, d.Index, eventLogIdentity(source, d)); e.ids[id] {
		e.repeated++
		return
	} else if len(e.ids) < maxEventLogsSeen {
		e.ids[id] = true
	}
	entity := e.entity(source, provider, d, true)
	if entity == nil {
		e.cutLogs++
		return
	}
	if (d.DocumentID == "" || strings.HasPrefix(d.DocumentID, redactedDocumentPrefix)) && e.repeatedContent(source, provider, entity.label, d) {
		e.repeated++
		return
	}
	key := entity.source + "\x00" + entity.label
	logs := e.logs[key]
	index := int(d.TimestampUTC.Sub(e.from) / e.bucket)
	if logs == nil {
		if len(e.logs) >= maxEventLogEntities {
			e.cutLogs++
			return
		}
		logs = &eventLogs{entity: entity, cells: map[int]*eventCell{}}
		e.logs[key] = logs
	}
	cell := logs.cells[index]
	if cell == nil {
		if e.cells >= maxEventLogCells {
			e.cutLogs++
			return
		}
		e.cells++
		cell = &eventCell{}
		logs.cells[index] = cell
	}
	cell.count++
	logs.total++
	if cell.first == nil && e.refs < rca.MaxEventRecords {
		e.refs++
		ref := e.reference(source, d)
		if d.DocumentID == "" {
			ref.ID = "event-" + sha256BytesHex([]byte(eventLogIdentity(source, d)))[:16]
		}
		cell.first = &rca.SeriesEventRecord{At: d.TimestampUTC.UTC(), Ref: ref}
	}
}

// series builds the event series, at most limit of them (negative for no
// limit), and says what was left out.
func (e *providerEvents) series(limit int) ([]rca.Series, []rca.Limitation) {
	e.boundRare()
	e.used = 0
	type events struct {
		entity  *eventEntity
		kind    string
		counts  map[int]int32
		records []rca.SeriesEventRecord
		total   int
		earlier []time.Time
	}
	byID := map[string]*events{}
	at := func(entity *eventEntity, kind string) *events {
		id := rca.SeriesEvent + "/" + printableSource(entity.source) + "/" + entity.label + "/" + kind
		found := byID[id]
		if found == nil {
			found = &events{entity: entity, kind: kind, counts: map[int]int32{}}
			byID[id] = found
		} else if found.entity != entity {
			// Two sets of entities whose labels read alike.
			merged := *found.entity
			merged.nodes, merged.also = addSeriesNodes(slices.Clone(merged.nodes), entity.nodes), append(slices.Clone(merged.also), entity.also...)
			found.entity = &merged
		}
		return found
	}
	for _, r := range e.rare {
		s := at(r.entity, r.kind)
		if r.earlier {
			s.earlier = append(s.earlier, r.record.At)
			continue
		}
		s.counts[int(r.record.At.Sub(e.from)/e.bucket)]++
		s.records = append(s.records, r.record)
		s.total++
	}
	for _, key := range slices.Sorted(maps.Keys(e.logs)) {
		logs := e.logs[key]
		s := at(logs.entity, eventErrorLog)
		for index, cell := range logs.cells {
			s.counts[index] += cell.count
			if cell.first != nil {
				s.records = append(s.records, *cell.first)
			}
		}
		s.total += logs.total
	}
	maps.DeleteFunc(byID, func(_ string, s *events) bool { return s.total == 0 })
	ids := slices.SortedFunc(maps.Keys(byID), func(a, b string) int {
		x, y := byID[a], byID[b]
		return cmp.Or(cmp.Compare(slices.Index(eventKindOrder, x.kind), slices.Index(eventKindOrder, y.kind)), cmp.Compare(y.total, x.total), cmp.Compare(a, b))
	})
	keep := min(len(ids), rca.MaxEventSeries)
	if limit >= 0 {
		keep = min(keep, limit)
	}
	var out []rca.Series
	for _, id := range ids[:keep] {
		x := byID[id]
		s := rca.Series{ID: id, Kind: rca.SeriesEvent, Events: rca.EventsRare, Unit: rca.SeriesUnitEvents, Measures: signatures.KindProviderEvent, Role: rca.RoleCause,
			// A rare event is placed where its bucket starts, so that one
			// spanning the end of a level is not lost to both sides of it.
			Observation: rca.ObservationSnapshot, Bucket: e.bucket, Nodes: slices.Clone(x.entity.nodes), Records: x.records, Earlier: x.earlier,
			Evidence: rca.EvidenceRef{Kind: "monitor_diagnostics", Locator: e.file + "#series=" + url.QueryEscape(id)}}
		switch x.kind {
		case eventErrorLog:
			s.Events, s.Observation = rca.EventsNoisy, rca.ObservationInterval
		case eventTargetDown:
			s.ClockUncertainty = rca.EventPollUncertainty
		case eventDeployment:
			s.Measures = signatures.KindDeployEvent
		case eventEviction:
			s.Measures = signatures.KindEviction
		case eventNode:
			s.Measures = signatures.KindNodeCondition
		case eventAlertPending:
			s.Role = rca.RoleDetail
		}
		for _, source := range append([]string{x.entity.source}, x.entity.also...) {
			if node := rca.SourceNodeID(source); e.bindings[source] != "" && !slices.Contains(s.Nodes, node) {
				s.Nodes = append(s.Nodes, node)
			}
		}
		slices.SortFunc(s.Records, func(a, b rca.SeriesEventRecord) int {
			return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.Ref.ID, b.Ref.ID))
		})
		s.Points = e.points(x.counts)
		e.used += x.total
		out = append(out, s)
	}
	return out, e.limitations(len(ids) - keep)
}

// points is every bucket with its count.
func (e *providerEvents) points(counts map[int]int32) []rca.SeriesPoint {
	out := make([]rca.SeriesPoint, int(math.Ceil(float64(e.to.Sub(e.from))/float64(e.bucket))))
	for i := range out {
		out[i] = rca.SeriesPoint{At: e.from.Add(time.Duration(i) * e.bucket), Value: float64(counts[i]), Valid: true}
	}
	return out
}

func (e *providerEvents) limitations(seriesCut int) []rca.Limitation {
	var out []rca.Limitation
	var cut []string
	if seriesCut > 0 {
		cut = append(cut, fmt.Sprintf("%d event series over the limit of %d or the series budget, error logs first", seriesCut, rca.MaxEventSeries))
	}
	if e.cutRare > 0 {
		cut = append(cut, fmt.Sprintf("%d problems, alerts and changes over the limit of %d, or between the first and latest times one alert fired", e.cutRare, rca.MaxEventRecords))
	}
	if e.cutLogs > 0 {
		cut = append(cut, fmt.Sprintf("%d error logs of more entities and times than are counted", e.cutLogs))
	}
	if e.undated > 0 {
		cut = append(cut, fmt.Sprintf("%d alerts and targets whose start the archive does not record", e.undated))
	}
	if len(cut) > 0 {
		out = append(out, rca.Limitation{Code: limitationProviderEventsCut, Detail: "left out " + strings.Join(cut, "; ")})
	}
	if len(e.sampled) > 0 {
		slices.Sort(e.sampled)
		out = append(out, rca.Limitation{Code: limitationProviderEventSample, Detail: "only part of the events of these sources was recorded, so their counts are lower bounds and quiet times prove nothing: " + nameSources(e.sampled)})
	}
	return out
}

func nameSources(names []string) string {
	const most = 5
	if len(names) <= most {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), len(names)-most)
}

// coverage is the provider_events coverage row.
func (e *providerEvents) coverage(limitations []rca.Limitation) rca.Coverage {
	c := rca.Coverage{Evidence: "provider_events", Status: rca.CoverageComplete, Detail: fmt.Sprintf("%d diagnostics archived, %d events used", e.read, e.used)}
	if e.outside > 0 {
		c.Detail += fmt.Sprintf(", %d outside the run's steady load and the %s before it", e.outside, rca.EventLead)
	}
	switch {
	case len(e.levels) == 0:
		c.Status, c.Detail = rca.CoverageNotUsed, "no steady load level to judge events in"
	case len(limitations) > 0:
		c.Status = rca.CoveragePartial
	}
	return c
}
