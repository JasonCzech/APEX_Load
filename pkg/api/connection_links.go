package api

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deeplink"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Connection kinds that carry trace link templates: the trace-lookup
// providers.
const (
	linkConnectionDynatrace = "dynatrace"
	linkConnectionELK       = "elk"

	connectionLinksDefinitionKind = storage.AnalysisDefinitionKindConnectionLinks
	// exemplarLinkWindow pads an exemplar's time on both sides of its link.
	exemplarLinkWindow = 5 * time.Minute
)

// traceLinkConnectionKinds maps a trace-lookup provider to the connection
// kind that holds its link templates.
var traceLinkConnectionKinds = map[string]string{
	monitorprovider.ProviderDynatrace:     linkConnectionDynatrace,
	monitorprovider.ProviderElasticsearch: linkConnectionELK,
}

// kibanaFieldName is a field name safe to place in a Discover KQL query
// inside the template's rison string.
var kibanaFieldName = regexp.MustCompile(`^[A-Za-z0-9_@][A-Za-z0-9_.@-]{0,127}$`)

// ConnectionLinkSettings are one connection's deep link templates, stored as
// a revisioned analysis definition. UIURL names Kibana in front of an
// Elasticsearch connection, whose API host is not its UI; links may target
// only the connection's hosts and that UI host.
type ConnectionLinkSettings struct {
	UIURL         string `json:"ui_url,omitempty"`
	TraceTemplate string `json:"trace_template,omitempty"`
	// WindowTemplate opens a time window of a run in the product, without a
	// trace or an entity: {from_utc} and {to_utc} only.
	WindowTemplate string `json:"window_template,omitempty"`
	// EntityTemplate opens a monitored entity in the product, optionally at a
	// time: {entity_id}, and {from_utc} and {to_utc}. It has no default, and
	// without it there are no entity links.
	EntityTemplate string `json:"entity_template,omitempty"`
}

// connectionLinkTarget is a connection's hosts and default trace template,
// resolved from storage.
type connectionLinkTarget struct {
	hosts []string
	// acceptsUIURL is true for connections whose product UI is a separate
	// host the project admin declares.
	acceptsUIURL bool
	defaultTrace func(ConnectionLinkSettings) string
	// defaultWindow is the connection's window template when none is saved,
	// or nil when the product has no default window view.
	defaultWindow func(ConnectionLinkSettings) string
}

func connectionLinksDefinitionID(kind, connectionID string) string {
	return "connection-links:" + kind + ":" + connectionID
}

// resolveConnectionLinkTarget loads a connection of the project and the hosts
// its links may target.
func (s *Server) resolveConnectionLinkTarget(project, kind, connectionID string) (*connectionLinkTarget, error) {
	switch kind {
	case linkConnectionDynatrace:
		store, ok := s.store.(storage.DynatraceConnectionStore)
		if !ok {
			return nil, errors.New("Dynatrace connection storage unavailable")
		}
		connection, err := store.GetDynatraceConnection(connectionID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, errLinkStorage
		}
		if connection == nil || connection.ProjectID != project {
			return nil, errConnectionNotFound
		}
		hosts := compactNonEmptyStrings(deeplink.HostOf(connection.EnvironmentURL), deeplink.HostOf(connection.PlatformURL))
		base := strings.TrimRight(firstNonEmptyString(connection.PlatformURL, connection.EnvironmentURL), "/")
		return &connectionLinkTarget{hosts: hosts, defaultTrace: func(ConnectionLinkSettings) string {
			if deeplink.HostOf(base) == "" {
				return ""
			}
			return base + "/ui/apps/dynatrace.distributedtracing/explorer?traceId={trace_id}"
		}}, nil
	case linkConnectionELK:
		store, ok := s.store.(interface {
			GetELKConnection(string) (*storage.ELKConnection, error)
		})
		if !ok {
			return nil, errors.New("Elasticsearch connection storage unavailable")
		}
		connection, err := store.GetELKConnection(connectionID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, errLinkStorage
		}
		if connection == nil || connection.ProjectID != project {
			return nil, errConnectionNotFound
		}
		// Search the connection's trace field when it has a plain name; a
		// free-text query otherwise.
		query := "%22{trace_id}%22"
		if field := strings.TrimSpace(connection.TraceIDField); kibanaFieldName.MatchString(field) {
			query = field + ":" + query
		}
		return &connectionLinkTarget{hosts: compactNonEmptyStrings(deeplink.HostOf(connection.Endpoint)), acceptsUIURL: true, defaultTrace: func(settings ConnectionLinkSettings) string {
			// Discover lives in Kibana, which is not the search endpoint; with
			// no Kibana URL there is no default.
			ui := strings.TrimRight(settings.UIURL, "/")
			if deeplink.HostOf(ui) == "" {
				return ""
			}
			return ui + "/app/discover#/?_g=(time:(from:'{from_utc}',to:'{to_utc}'))&_a=(query:(language:kuery,query:'" + query + "'))"
		}, defaultWindow: func(settings ConnectionLinkSettings) string {
			// The trace default's Discover view over the same time range,
			// without the trace query.
			ui := strings.TrimRight(settings.UIURL, "/")
			if deeplink.HostOf(ui) == "" {
				return ""
			}
			return ui + "/app/discover#/?_g=(time:(from:'{from_utc}',to:'{to_utc}'))"
		}}, nil
	}
	return nil, errConnectionNotFound
}

var (
	errConnectionNotFound = errors.New("connection not found in project")
	errLinkStorage        = errors.New("link settings unavailable")
)

// allowedHosts adds the configured UI host to the connection's own hosts.
func (t *connectionLinkTarget) allowedHosts(settings ConnectionLinkSettings) []string {
	hosts := append([]string(nil), t.hosts...)
	if host := deeplink.HostOf(settings.UIURL); t.acceptsUIURL && host != "" {
		hosts = append(hosts, host)
	}
	return hosts
}

// traceTemplate is the saved template, or the connection's default.
func (t *connectionLinkTarget) traceTemplate(settings ConnectionLinkSettings) string {
	if strings.TrimSpace(settings.TraceTemplate) != "" {
		return settings.TraceTemplate
	}
	return t.defaultTrace(settings)
}

// windowTemplate is the saved window template, or the connection's default
// (none for products without a default window view).
func (t *connectionLinkTarget) windowTemplate(settings ConnectionLinkSettings) string {
	if strings.TrimSpace(settings.WindowTemplate) != "" {
		return settings.WindowTemplate
	}
	if t.defaultWindow == nil {
		return ""
	}
	return t.defaultWindow(settings)
}

// Settings a link problem names.
const (
	linkSettingUIURL          = "ui_url"
	linkSettingTraceTemplate  = "trace_template"
	linkSettingWindowTemplate = "window_template"
	linkSettingEntityTemplate = "entity_template"
)

// connectionLinkFault is a link setting that does not fit its connection. The
// links of the others are still made.
type connectionLinkFault struct{ setting, reason string }

// validateConnectionLinkSettings is the first of connectionLinkFaults as an error.
func validateConnectionLinkSettings(target *connectionLinkTarget, settings ConnectionLinkSettings) error {
	faults := connectionLinkFaults(target, settings)
	if len(faults) == 0 {
		return nil
	}
	return errors.New(faults[0].setting + ": " + faults[0].reason)
}

// connectionLinkFaults checks the UI URL and the templates in effect, which are
// the connection's defaults when none is saved.
func connectionLinkFaults(target *connectionLinkTarget, settings ConnectionLinkSettings) []connectionLinkFault {
	var out []connectionLinkFault
	fault := func(setting, reason string) { out = append(out, connectionLinkFault{setting, reason}) }
	// check reports a template that names one of the refused placeholders or is no
	// valid link to the connection.
	check := func(setting, template string, refused ...string) {
		for _, name := range refused {
			if strings.Contains(template, "{"+name+"}") {
				fault(setting, "it cannot use {"+name+"}")
				return
			}
		}
		if err := deeplink.Validate(template, target.allowedHosts(settings)); err != nil {
			fault(setting, err.Error())
		}
	}
	if raw := strings.TrimSpace(settings.UIURL); raw != "" {
		if !target.acceptsUIURL {
			fault(linkSettingUIURL, "it applies only to Elasticsearch (Kibana) connections")
		} else if u, err := url.Parse(raw); err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(raw) > 2048 || strings.ContainsAny(raw, "{} \t\r\n") {
			// Braces would put placeholders into the default template's path.
			fault(linkSettingUIURL, "it must be an https origin with an optional path")
		}
	}
	if template := target.traceTemplate(settings); template != "" {
		check(linkSettingTraceTemplate, template)
	}
	if template := target.windowTemplate(settings); template != "" {
		// A window link opens a time range; a run's windows name no trace
		// and no entity, so a template that needs one would never expand.
		check(linkSettingWindowTemplate, template, deeplink.TraceID, deeplink.EntityID)
	}
	if template := settings.EntityTemplate; template != "" {
		if !strings.Contains(template, "{"+deeplink.EntityID+"}") {
			fault(linkSettingEntityTemplate, "it must use {entity_id}")
		} else {
			check(linkSettingEntityTemplate, template, deeplink.TraceID)
		}
	}
	return out
}

// loadConnectionLinkSettings reads the latest saved settings and revision;
// zero settings when none were saved.
func (s *Server) loadConnectionLinkSettings(project, kind, connectionID string) (ConnectionLinkSettings, int64, error) {
	store, ok := s.store.(storage.AnalysisDefinitionStore)
	if !ok {
		return ConnectionLinkSettings{}, 0, errors.New("link settings storage unavailable")
	}
	definition, err := store.GetAnalysisDefinition(project, connectionLinksDefinitionID(kind, connectionID), 0)
	if errors.Is(err, sql.ErrNoRows) {
		return ConnectionLinkSettings{}, 0, nil
	}
	if err != nil {
		return ConnectionLinkSettings{}, 0, errLinkStorage
	}
	if definition == nil || definition.Kind != connectionLinksDefinitionKind {
		return ConnectionLinkSettings{}, 0, nil
	}
	revision := definition.Revision
	if definition.Deleted {
		return ConnectionLinkSettings{}, revision, nil
	}
	var settings ConnectionLinkSettings
	if err := json.Unmarshal(definition.Definition, &settings); err != nil {
		return ConnectionLinkSettings{}, revision, errLinkStorage
	}
	return settings, revision, nil
}

// ConnectionLinksResponse reports saved settings and the template in effect.
type ConnectionLinksResponse struct {
	Kind          string                 `json:"kind"`
	ConnectionID  string                 `json:"connection_id"`
	Revision      int64                  `json:"revision"`
	Settings      ConnectionLinkSettings `json:"settings"`
	TraceTemplate string                 `json:"effective_trace_template,omitempty"`
	// WindowTemplate is the window template in effect, if any.
	WindowTemplate string `json:"effective_window_template,omitempty"`
	// Problem says why a template in effect no longer fits the connection, as
	// after its address changed: reports have no such links until it is fixed.
	Problem string `json:"problem,omitempty"`
}

// connectionLinksRequest is a PUT body; Revision is the one being replaced.
type connectionLinksRequest struct {
	Revision int64 `json:"revision"`
	ConnectionLinkSettings
}

func (s *Server) handleConnectionLinks(w http.ResponseWriter, r *http.Request) {
	project, kind, connectionID := r.PathValue("id"), r.PathValue("kind"), r.PathValue("connection_id")
	target, err := s.resolveConnectionLinkTarget(project, kind, connectionID)
	if errors.Is(err, errConnectionNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	settings, revision, err := s.loadConnectionLinkSettings(project, kind, connectionID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if r.Method == http.MethodPut {
		var request connectionLinksRequest
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if !decodeJSONBody(w, r, &request) {
			return
		}
		next := ConnectionLinkSettings{UIURL: strings.TrimSpace(request.UIURL), TraceTemplate: strings.TrimSpace(request.TraceTemplate), WindowTemplate: strings.TrimSpace(request.WindowTemplate), EntityTemplate: strings.TrimSpace(request.EntityTemplate)}
		if err := validateConnectionLinkSettings(target, next); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		body, _ := json.Marshal(next)
		store := s.store.(storage.AnalysisDefinitionStore)
		saved, err := store.SaveAnalysisDefinition(storage.AnalysisDefinition{
			ID: connectionLinksDefinitionID(kind, connectionID), ProjectID: project, Kind: connectionLinksDefinitionKind,
			Name: kind + " connection links", Definition: body,
		}, request.Revision)
		if err != nil {
			writeError(w, http.StatusConflict, "link settings revision conflict or resource limit")
			return
		}
		s.recordAuditEvent(r, "connection_links.save", "success", "connection_links", saved.ID, project, map[string]any{"revision": saved.Revision, "kind": kind})
		settings, revision = next, saved.Revision
	}
	response := ConnectionLinksResponse{Kind: kind, ConnectionID: connectionID, Revision: revision, Settings: settings, TraceTemplate: target.traceTemplate(settings), WindowTemplate: target.windowTemplate(settings)}
	if err := validateConnectionLinkSettings(target, settings); err != nil {
		response.Problem = err.Error()
	}
	writeJSON(w, http.StatusOK, response)
}

// ExemplarLink opens one exemplar's trace in a provider.
type ExemplarLink struct {
	Provider     string `json:"provider"`
	ConnectionID string `json:"connection_id"`
	URL          string `json:"url"`
}

// LinkedExemplar is an archived exemplar with its provider links.
type LinkedExemplar struct {
	ArchiveExemplar
	Links []ExemplarLink `json:"links"`
}

// ExemplarPage is one page of a run's archived exemplars. CaptureTruncated
// means the archive kept fewer exemplars than the run selected, not that
// more pages follow; Total counts the exemplars matching every applied filter
// across all pages. Sort is the order applied: duration_desc (errors first,
// then slowest, across the whole run) or time (the archive's file order).
// LinksUnavailable means the link settings could not be read, so exemplars
// carry no links.
type ExemplarPage struct {
	Exemplars        []LinkedExemplar `json:"exemplars"`
	Total            int              `json:"total"`
	Sort             string           `json:"sort"`
	CaptureTruncated bool             `json:"capture_truncated"`
	LinksUnavailable bool             `json:"links_unavailable,omitempty"`
}

// traceLinkTarget is one of a run's trace-capable connections with its
// template compiled once for the page.
type traceLinkTarget struct {
	provider, connectionID string
	template               *deeplink.Template
}

// runLinkConnection is one of a run's trace-capable connections with its
// link settings.
type runLinkConnection struct {
	provider, connectionID string
	target                 *connectionLinkTarget
	settings               ConnectionLinkSettings
}

// runLinkConnections are the run's trace-capable connections: its legacy
// ELK and Dynatrace captures and its trace-lookup monitor sources. A
// connection that is gone has none.
func (s *Server) runLinkConnections(test *ManagedTest) ([]runLinkConnection, error) {
	type ref struct{ provider, id string }
	refs := map[ref]bool{}
	if test.ELKCapture != nil && test.ELKCapture.ConnectionID != "" {
		refs[ref{monitorprovider.ProviderElasticsearch, test.ELKCapture.ConnectionID}] = true
	}
	if test.DynatraceCapture != nil && test.DynatraceCapture.ConnectionID != "" {
		refs[ref{monitorprovider.ProviderDynatrace, test.DynatraceCapture.ConnectionID}] = true
	}
	if monitors, ok := s.store.(storage.RunMonitorStore); ok {
		jobs, err := monitors.ListRunMonitorJobs(test.ProjectID, test.ID)
		if err != nil {
			return nil, err
		}
		for _, job := range jobs {
			if d, ok := monitorprovider.Lookup(job.Source.Pack); ok && d.SupportsTraceLookup && job.Source.ConnectionID != "" {
				refs[ref{d.ProviderName, job.Source.ConnectionID}] = true
			}
		}
	}
	ordered := make([]ref, 0, len(refs))
	for r := range refs {
		if traceLinkConnectionKinds[r.provider] != "" {
			ordered = append(ordered, r)
		}
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].provider != ordered[j].provider {
			return ordered[i].provider < ordered[j].provider
		}
		return ordered[i].id < ordered[j].id
	})
	var out []runLinkConnection
	for _, r := range ordered {
		kind := traceLinkConnectionKinds[r.provider]
		target, err := s.resolveConnectionLinkTarget(test.ProjectID, kind, r.id)
		if errors.Is(err, errConnectionNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		settings, _, err := s.loadConnectionLinkSettings(test.ProjectID, kind, r.id)
		if err != nil {
			return nil, err
		}
		out = append(out, runLinkConnection{provider: r.provider, connectionID: r.id, target: target, settings: settings})
	}
	return out, nil
}

// RunLinkProblem says why a run's connection has fewer links than it is set up
// for: a link setting that no longer fits it, whose links alone are missing.
type RunLinkProblem struct {
	Provider     string `json:"provider"`
	ConnectionID string `json:"connection_id"`
	// Setting is ui_url, trace_template, window_template or entity_template.
	Setting string `json:"setting"`
	Reason  string `json:"reason"`
}

// runLinkProblems are the connections' link settings that no longer fit them, whose
// templates compileRunLinkTargets leaves out.
func runLinkProblems(connections []runLinkConnection) []RunLinkProblem {
	var out []RunLinkProblem
	for _, c := range connections {
		for _, f := range connectionLinkFaults(c.target, c.settings) {
			out = append(out, RunLinkProblem{Provider: c.provider, ConnectionID: c.connectionID, Setting: f.setting, Reason: f.reason})
		}
	}
	return out
}

// compileRunLinkTargets compiles one template of each of a run's
// connections; a connection without that template, or whose saved template
// no longer fits its hosts, has no links (runLinkProblems).
func compileRunLinkTargets(connections []runLinkConnection, template func(runLinkConnection) string) []traceLinkTarget {
	var out []traceLinkTarget
	for _, connection := range connections {
		raw := template(connection)
		if raw == "" {
			continue
		}
		if compiled, err := deeplink.Compile(raw, connection.target.allowedHosts(connection.settings)); err == nil {
			out = append(out, traceLinkTarget{provider: connection.provider, connectionID: connection.connectionID, template: compiled})
		}
	}
	return out
}

// runTraceLinkTargets are the run's trace link templates, compiled.
func (s *Server) runTraceLinkTargets(test *ManagedTest) ([]traceLinkTarget, error) {
	connections, err := s.runLinkConnections(test)
	if err != nil {
		return nil, err
	}
	return compileRunLinkTargets(connections, func(c runLinkConnection) string { return c.target.traceTemplate(c.settings) }), nil
}

// runWindowLinkTargets are the run's window link templates, compiled.
func (s *Server) runWindowLinkTargets(test *ManagedTest) ([]traceLinkTarget, error) {
	connections, err := s.runLinkConnections(test)
	if err != nil {
		return nil, err
	}
	return compileRunLinkTargets(connections, func(c runLinkConnection) string { return c.target.windowTemplate(c.settings) }), nil
}

// maxRCAWindowLinkSpan bounds the window a root-cause link opens.
const maxRCAWindowLinkSpan = 7 * 24 * time.Hour

// RCAWindowLinks are links that open one time window of a run in its trace
// providers. LinksUnavailable means the link settings could not be read.
type RCAWindowLinks struct {
	Links            []ExemplarLink `json:"links"`
	LinksUnavailable bool           `json:"links_unavailable,omitempty"`
}

// handleGetRCAWindowLinks returns links that open a time window of the run
// (from and to, RFC 3339) in each of its trace providers that has a window
// template.
func (s *Server) handleGetRCAWindowLinks(w http.ResponseWriter, r *http.Request) {
	test, ok := s.archiveDomainService().GetTestSummary(r.PathValue("id"))
	if !ok || test == nil {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	query := r.URL.Query()
	from, fromErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(query.Get("from")))
	to, toErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(query.Get("to")))
	if fromErr != nil || toErr != nil || !to.After(from) || to.Sub(from) > maxRCAWindowLinkSpan {
		writeError(w, http.StatusBadRequest, "from and to must be RFC 3339 times, from before to, at most 7 days apart")
		return
	}
	out := RCAWindowLinks{Links: []ExemplarLink{}}
	targets, err := s.runWindowLinkTargets(test)
	if err != nil {
		slog.Warn("root-cause window links unavailable", "test_id", test.ID, "error", err)
		out.LinksUnavailable = true
		writeJSON(w, http.StatusOK, out)
		return
	}
	values := deeplink.Values{From: from, To: to}
	for _, t := range targets {
		if link, err := t.template.Expand(values); err == nil {
			out.Links = append(out.Links, ExemplarLink{Provider: t.provider, ConnectionID: t.connectionID, URL: link})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

var errArchivedExemplarInvalid = errors.New("archived exemplar is invalid")

// forEachArchivedExemplar calls visit for each exemplar of a run, with its place
// in the archive's file order. The manifest must name an exemplars file.
func forEachArchivedExemplar(record *storage.RunArchiveRecord, manifest *RunArchiveManifest, visit func(seq int, exemplar ArchiveExemplar)) error {
	file, _, err := openArchiveArtifactForRead(record.ArchivePath, manifest.ExemplarsFile)
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for seq := 0; scanner.Scan(); seq++ {
		var exemplar ArchiveExemplar
		if err := json.Unmarshal(scanner.Bytes(), &exemplar); err != nil {
			return errArchivedExemplarInvalid
		}
		visit(seq, exemplar)
	}
	return scanner.Err()
}

// linkExemplar adds the links that open an exemplar's trace in each target.
func linkExemplar(exemplar ArchiveExemplar, targets []traceLinkTarget) LinkedExemplar {
	linked := LinkedExemplar{ArchiveExemplar: exemplar, Links: []ExemplarLink{}}
	values := deeplink.Values{TraceID: exemplar.TraceID, From: exemplar.Timestamp.Add(-exemplarLinkWindow), To: exemplar.Timestamp.Add(exemplarLinkWindow)}
	for _, t := range targets {
		if link, err := t.template.Expand(values); err == nil {
			linked.Links = append(linked.Links, ExemplarLink{Provider: t.provider, ConnectionID: t.connectionID, URL: link})
		}
	}
	return linked
}

// handleGetRunArchiveExemplars pages through a run's post-run exemplars,
// optionally for one group, transaction name, population, reason and time
// window, each with deep links into the run's trace providers. sort is
// duration_desc (default: errors first, then slowest, across the whole run)
// or time (the archive's file order).
func (s *Server) handleGetRunArchiveExemplars(w http.ResponseWriter, r *http.Request) {
	test, record, lease, ok := s.requireRunArchiveTest(w, r)
	if !ok {
		return
	}
	defer lease.Release()
	page, ok := parseArchivePage(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	nameSet, _, nameErr := parseArchiveScopedNames(query["name"])
	if nameErr != "" {
		writeError(w, http.StatusBadRequest, nameErr)
		return
	}
	group, population := strings.TrimSpace(query.Get("group")), strings.TrimSpace(query.Get("population"))
	reason := strings.TrimSpace(query.Get("reason"))
	if reason != "" && !validExemplarReason(reason) {
		writeError(w, http.StatusBadRequest, "invalid reason: want error, slowest_success or near_median")
		return
	}
	order := strings.TrimSpace(query.Get("sort"))
	switch order {
	case "":
		order = exemplarSortDuration
	case exemplarSortDuration, exemplarSortTime:
	default:
		writeError(w, http.StatusBadRequest, "invalid sort: want duration_desc or time")
		return
	}
	// from, to, and active VUser bounds filter the exemplars' timestamps.
	scope, scopeErr := parseArchiveIntervalScopeQuery(query)
	if scopeErr != "" {
		writeError(w, http.StatusBadRequest, scopeErr)
		return
	}
	var matcher *archiveIntervalMatcher
	if scope.active() {
		builtMatcher, err := buildArchiveIntervalMatcher(record, scope)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read archive interval summaries: "+err.Error())
			return
		}
		matcher = builtMatcher
	}
	manifest, err := loadRunArchiveManifestFromRecord(record)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read archive manifest")
		return
	}
	out := ExemplarPage{Exemplars: []LinkedExemplar{}, Sort: order, CaptureTruncated: manifest.ExemplarsTruncated}
	if manifest.ExemplarsFile == "" {
		writeJSON(w, http.StatusOK, out)
		return
	}
	// Exemplars are read from the archive; links are secondary, so a link
	// settings failure leaves them unlinked rather than failing the page.
	targets, err := s.runTraceLinkTargets(test)
	if err != nil {
		slog.Warn("exemplar trace links unavailable", "test_id", test.ID, "error", err)
		out.LinksUnavailable, targets = true, nil
	}
	// The default order ranks the whole file but keeps only the page's
	// offset+limit best, so memory follows the page, not the archive.
	keep := page.Offset + page.Limit
	if page.Limit == 0 {
		keep = 0
	} else if keep < page.Offset {
		keep = math.MaxInt
	}
	top := &exemplarTopK{k: keep}
	err = forEachArchivedExemplar(record, manifest, func(seq int, exemplar ArchiveExemplar) {
		if len(nameSet) > 0 {
			if _, ok := nameSet[exemplar.Name]; !ok {
				return
			}
		}
		if group != "" && exemplar.Group != group || population != "" && exemplar.Population != population ||
			reason != "" && exemplar.Reason != reason ||
			!scope.matchesTimestamp(exemplar.Timestamp) ||
			(matcher != nil && !matcher.matchesTimestamp(exemplar.Timestamp.UTC())) {
			return
		}
		out.Total++
		if order == exemplarSortDuration {
			top.offer(rankedExemplar{ArchiveExemplar: exemplar, seq: seq})
			return
		}
		if out.Total <= page.Offset || len(out.Exemplars) >= page.Limit {
			return
		}
		out.Exemplars = append(out.Exemplars, linkExemplar(exemplar, targets))
	})
	if errors.Is(err, errArchivedExemplarInvalid) {
		writeError(w, http.StatusInternalServerError, errArchivedExemplarInvalid.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read archive exemplars")
		return
	}
	if order == exemplarSortDuration {
		ranked := top.ranked()
		for index := page.Offset; index < len(ranked) && len(out.Exemplars) < page.Limit; index++ {
			out.Exemplars = append(out.Exemplars, linkExemplar(ranked[index].ArchiveExemplar, targets))
		}
	}
	writeJSON(w, http.StatusOK, out)
}
