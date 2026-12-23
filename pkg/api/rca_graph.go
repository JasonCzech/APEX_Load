package api

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"slices"
	"strings"
	"unicode"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Graph evidence limitations the archive adapter adds.
const limitationGraphEvidenceCut = "graph_evidence_cut"

// Bounds on the graph evidence one archive contributes, beyond the graph's
// own node and edge budgets.
const (
	maxGraphCalls               = 20000
	maxGraphObservedPerSource   = 1000
	maxGraphScopedNodes         = 10000
	maxRCADefinitionsPerProject = 1000
	rcaDefinitionsPage          = 100
	maxRCAMappingFieldBytes     = 512
	maxRCAMappingEntityIDBytes  = 256
)

// rcaMappingDefinition is the body of an rca_mapping analysis definition.
type rcaMappingDefinition struct {
	Dependency string `json:"dependency"`
	Provider   string `json:"provider"`
	EntityID   string `json:"entity_id"`
	EntityName string `json:"entity_name,omitempty"`
	// NodeID names, in place of a provider's entity, something the run's graph
	// shows from monitor points' labels (rca.MappableNodeID).
	NodeID   string `json:"node_id,omitempty"`
	Decision string `json:"decision"`
}

func plainText(value string, limit int) bool {
	return value != "" && len(value) <= limit && strings.IndexFunc(value, unicode.IsControl) < 0
}

// validateRCAMappingDefinition checks a mapping decision: a dependency label
// as the graph names it, a governed provider and an entity ID, or else a graph
// node's ID, and a decision.
func validateRCAMappingDefinition(raw json.RawMessage) error {
	var m rcaMappingDefinition
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&m) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return errors.New("invalid root-cause mapping")
	}
	switch {
	case !plainText(m.Dependency, maxRCAMappingFieldBytes):
		return errors.New("dependency must be a dependency label of at most 512 bytes")
	case m.NodeID != "" && (m.Provider != "" || m.EntityID != ""):
		return errors.New("node_id replaces provider and entity_id; give one or the other")
	case m.NodeID != "" && (!plainText(m.NodeID, maxRCAMappingFieldBytes) || !rca.MappableNodeID(m.NodeID)):
		return errors.New("node_id must be a workload:<namespace>/<name>, service:<name>, node:<name> or infrastructure:host:<name> node of the graph; map a pod's workload rather than the pod")
	case m.NodeID == "" && !monitorprovider.KnownProviderName(m.Provider):
		return errors.New("provider must be a governed monitoring provider")
	case m.NodeID == "" && !plainText(m.EntityID, maxRCAMappingEntityIDBytes):
		return errors.New("entity_id must be at most 256 bytes")
	case m.EntityName != "" && !plainText(m.EntityName, maxRCAMappingEntityIDBytes):
		return errors.New("entity_name must be at most 256 bytes")
	case m.Decision != rca.MappingApproved && m.Decision != rca.MappingRejected:
		return errors.New("decision must be approved or rejected")
	}
	return nil
}

// loadRCAMappings reads a project's current mapping decisions, ordered by
// ID, and their digest.
func loadRCAMappings(store any, project string) ([]rca.GraphMapping, string, error) {
	return loadRCADefinitions(store, project, storage.AnalysisDefinitionKindRCAMapping, func(d storage.AnalysisDefinition) (rca.GraphMapping, bool) {
		var m rcaMappingDefinition
		if json.Unmarshal(d.Definition, &m) != nil {
			return rca.GraphMapping{}, false
		}
		return rca.GraphMapping{ID: d.ID, Revision: d.Revision, Dependency: m.Dependency, Provider: m.Provider, EntityID: m.EntityID, EntityName: m.EntityName, NodeID: m.NodeID, Decision: m.Decision}, true
	}, func(a, b rca.GraphMapping) int { return strings.Compare(a.ID, b.ID) })
}

// loadRCADefinitions reads a project's current decisions of one kind, in
// order, and a digest that changes whenever any of them does. A project with
// none has an empty digest.
func loadRCADefinitions[T any](store any, project, kind string, read func(storage.AnalysisDefinition) (T, bool), order func(a, b T) int) ([]T, string, error) {
	definitions, ok := store.(storage.AnalysisDefinitionStore)
	if !ok {
		return nil, "", nil
	}
	out := []T{}
	for offset := 0; offset < maxRCADefinitionsPerProject; offset += rcaDefinitionsPage {
		page, err := definitions.ListAnalysisDefinitions(project, kind, rcaDefinitionsPage, offset)
		if err != nil {
			return nil, "", err
		}
		for _, d := range page {
			if d.Deleted {
				continue
			}
			if decision, ok := read(d); ok {
				out = append(out, decision)
			}
		}
		if len(page) < rcaDefinitionsPage {
			break
		}
	}
	if len(out) == 0 {
		return out, "", nil
	}
	slices.SortFunc(out, order)
	body, err := json.Marshal(out)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(body)
	return out, hex.EncodeToString(sum[:]), nil
}

// graphCallCollector keeps a run's distinct archived calls, within bounds, and
// which transactions ran inside which.
//
// A request row names at most its innermost transaction, and no row names the
// one around a transaction, so both are read from time, by the time anatomy's
// claim rule: what a VUser finished during a transaction, that transaction
// covers. A VUser's rows are archived as they complete, so a transaction's
// row comes after everything it covers.
type graphCallCollector struct {
	calls map[rca.GraphCall]bool
	// pages are the calls to page hosts, bounded apart so that they never
	// crowd out others: keepPageHosts adds those that are judged to calls.
	// cutHosts are the hosts of those there was no room for.
	pages     map[rca.GraphCall]bool
	cutHosts  map[string]bool
	nested    map[rca.GraphNesting]bool
	truncated bool
	// transactions says the run had any.
	transactions bool
	// finished are, per VUser, the latest of each request without a
	// transaction's name and of each transaction.
	finished map[timeAnatomyIdentity][]finishedWork
	held     int
	// unplaced says some rows could not be placed: they carry no VUser, or
	// there were too many to remember.
	unplaced bool
}

type finishedWork struct {
	// call has an Action for a request and only a Transaction for one.
	call           rca.GraphCall
	startNs, endNs int64
	epoch          int64
}

// limitationCallMembershipIncomplete: which transaction made every call is
// not known, so no dependency is ruled out for a transaction.
const limitationCallMembershipIncomplete = "call_membership_incomplete"

// maxFinishedWork bounds what the collector remembers across VUsers. A
// variable so tests can reach it.
var maxFinishedWork = 500_000

func newGraphCallCollector() *graphCallCollector {
	return &graphCallCollector{calls: map[rca.GraphCall]bool{}, pages: map[rca.GraphCall]bool{}, cutHosts: map[string]bool{}, nested: map[rca.GraphNesting]bool{}, finished: map[timeAnatomyIdentity][]finishedWork{}}
}

// add records the call an archived row made: its action, the dependency it
// reached and the business transaction that enclosed it. pageHosts are the hosts
// a browser action's page loaded from, each a call of its own.
func (c *graphCallCollector) add(tx *TransactionEvent, pageHosts ...string) {
	population := eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType)
	var call rca.GraphCall
	switch population {
	case "transaction":
		call, c.transactions = rca.GraphCall{Transaction: tx.ActionName}, true
	case "action":
		call = rca.GraphCall{Transaction: tx.SourceTransaction, Action: tx.ActionName, DependencyType: tx.DependencyType, Target: tx.DependencyTarget}
	default:
		return
	}
	if call.Action == "" && call.Transaction == "" {
		return
	}
	calls := []rca.GraphCall{call}
	if population == "action" {
		for _, host := range pageHosts {
			page := call
			page.DependencyType, page.Target = rca.DependencyBrowser, host
			calls = append(calls, page)
		}
	}
	for _, call := range calls {
		c.record(call)
		if (call.Action == "" || call.Transaction == "") && !timeAnatomyRequestExcluded(tx) {
			c.place(tx, call)
		}
	}
}

// keepPageHosts keeps the calls to the page hosts that are judged.
func (c *graphCallCollector) keepPageHosts(judged map[string]bool) {
	for call := range c.pages {
		if judged[call.Target] {
			c.calls[call] = true
		}
	}
	for host := range c.cutHosts {
		c.truncated = c.truncated || judged[host]
	}
	clear(c.pages)
}

// incomplete reports whether a transaction may have made a call no row ties
// to it.
func (c *graphCallCollector) incomplete() bool { return c.unplaced && c.transactions }

func (c *graphCallCollector) record(call rca.GraphCall) {
	if call.DependencyType == rca.DependencyBrowser {
		if !c.pages[call] && len(c.pages) >= maxGraphCalls {
			// A script has at most rca.MaxBrowserHostCandidates of them.
			c.cutHosts[call.Target] = true
			return
		}
		c.pages[call] = true
		return
	}
	if c.calls[call] {
		return
	}
	if len(c.calls) >= maxGraphCalls {
		c.truncated = true
		return
	}
	c.calls[call] = true
}

// place gives a transaction what its VUser finished during it, and remembers
// the row for the transactions still open around it.
func (c *graphCallCollector) place(tx *TransactionEvent, call rca.GraphCall) {
	identity, quality := timeAnatomyIdentityOf(tx.Group, tx.VUserID, tx.VUserLifetime)
	start, end, ok := timeAnatomyWindow(tx.Timestamp, tx.DurationMs, tx.ElapsedMs)
	if quality == timeAnatomyIdentityNone || !ok {
		c.unplaced = true
		return
	}
	work := finishedWork{call: call, startNs: start, endNs: end, epoch: timeAnatomyDispatchEpoch(tx)}
	mine := c.finished[identity]
	if call.Action == "" {
		for _, w := range mine {
			// In the clock's slack before the start, only what still ran then.
			covered := timeAnatomyClaims(start, end, w.startNs) && (w.startNs >= start || w.endNs > start)
			if !covered || w.call == call || !timeAnatomyDispatchClaimable(work.epoch, w.epoch) {
				continue
			}
			if w.call.Action != "" {
				inside := w.call
				inside.Transaction = call.Transaction
				c.record(inside)
			} else if nesting := (rca.GraphNesting{Outer: call.Transaction, Inner: w.call.Transaction}); !c.nested[nesting] {
				if len(c.nested) >= maxGraphCalls {
					c.truncated = true
					continue
				}
				c.nested[nesting] = true
			}
		}
	}
	// A transaction still open now covers a row's latest occurrence if it
	// covers any, so one of each is enough.
	for i := range mine {
		if mine[i].call == call {
			mine[i] = work
			return
		}
	}
	if c.held >= maxFinishedWork {
		c.unplaced = true
		return
	}
	c.held++
	c.finished[identity] = append(mine, work)
}

func (c *graphCallCollector) list() []rca.GraphCall {
	out := slices.Collect(maps.Keys(c.calls))
	slices.SortFunc(out, func(a, b rca.GraphCall) int {
		return strings.Compare(a.Transaction+"\x00"+a.Action+"\x00"+a.DependencyType+"\x00"+a.Target, b.Transaction+"\x00"+b.Action+"\x00"+b.DependencyType+"\x00"+b.Target)
	})
	return out
}

func (c *graphCallCollector) nestings() []rca.GraphNesting {
	return slices.SortedFunc(maps.Keys(c.nested), func(a, b rca.GraphNesting) int {
		return cmp.Or(strings.Compare(a.Outer, b.Outer), strings.Compare(a.Inner, b.Inner))
	})
}

// graphObservationCollector records what each monitor source's points name:
// provider entities and infrastructure.
type graphObservationCollector struct {
	sources map[string]*rca.GraphObservation
	seen    map[string]bool
	// workloads and hosts count what each source covers.
	workloads, hosts map[string]map[string]bool
	// things count, by source and metric, what points that name neither tell
	// apart by labels nothing here knows.
	things map[string]map[string]map[string]bool
	// scopes are the cluster and the environment each node was first named
	// under, and shared the nodes named under two.
	scopes    map[string]map[string]string
	shared    map[string]bool
	truncated bool
}

func newGraphObservationCollector() *graphObservationCollector {
	return &graphObservationCollector{sources: map[string]*rca.GraphObservation{}, seen: map[string]bool{}, workloads: map[string]map[string]bool{}, hosts: map[string]map[string]bool{},
		things: map[string]map[string]map[string]bool{}, scopes: map[string]map[string]string{}, shared: map[string]bool{}}
}

func (c *graphObservationCollector) observe(point analysis.MetricPoint) {
	if point.Source == "" {
		return
	}
	// A collector's point names no provider and no entity, only what its
	// dimensions do; its host is the collector's.
	provider := analysis.ProviderMeasurement{}
	if point.Provider != nil {
		provider = *point.Provider
	}
	o := c.sources[point.Source]
	if o == nil {
		o = &rca.GraphObservation{SourceID: point.Source, Provider: provider.Name, Infrastructure: map[string][]string{}}
		c.sources[point.Source] = o
	}
	add := func(key string, record func()) {
		if c.seen[point.Source+"\x00"+key] {
			return
		}
		if len(o.Entities)+len(o.Placements)+infrastructureCount(o) >= maxGraphObservedPerSource {
			c.truncated = true
			return
		}
		c.seen[point.Source+"\x00"+key] = true
		record()
	}
	for _, key := range slices.Sorted(maps.Keys(provider.EntityIDs)) {
		if key == providerSeriesEntityKey {
			// A hash of one series' labels is no entity.
			continue
		}
		id := monitorEntityKey(provider.Name, key, provider.EntityIDs[key])
		if id != "" {
			add("entity\x00"+id, func() { o.Entities = append(o.Entities, id) })
		}
	}
	places := placesOf(point.Dimensions)
	places.each(func(kind, value string) {
		add("infra\x00"+kind+"\x00"+value, func() { o.Infrastructure[kind] = append(o.Infrastructure[kind], value) })
	})
	if places.pod != "" && places.node != "" {
		add("infra\x00"+rca.InfraNode+"\x00"+places.node, func() {
			o.Infrastructure[rca.InfraNode] = append(o.Infrastructure[rca.InfraNode], places.node)
		})
	}
	if places.pod != "" && (places.workload != "" || places.node != "") {
		placement := rca.GraphPlacement{Pod: places.pod, Workload: places.workload, Node: places.node}
		add("place\x00"+strings.Join([]string{placement.Pod, placement.Workload, placement.Node}, "\x00"), func() { o.Placements = append(o.Placements, placement) })
	}
	workload, host := places.covered(provider)
	c.workloads[point.Source] = countPlace(c.workloads[point.Source], workload)
	c.hosts[point.Source] = countPlace(c.hosts[point.Source], host)
	things := 0
	if workload == "" && host == "" && point.MetricName != "" {
		if c.things[point.Source] == nil {
			c.things[point.Source] = map[string]map[string]bool{}
		}
		if metrics := c.things[point.Source]; metrics[point.MetricName] != nil || len(metrics) < maxGraphObservedPerSource {
			metrics[point.MetricName] = countPlace(metrics[point.MetricName], labelledThing(point.Dimensions))
			things = len(metrics[point.MetricName])
		}
	}
	o.Covers = max(o.Covers, len(c.workloads[point.Source]), len(c.hosts[point.Source]), things)
	c.scope(point, places)
}

// scope notes which cluster and environment a point's labels put its places
// in. A loopback host is another one for each source.
func (c *graphObservationCollector) scope(point analysis.MetricPoint, places pointPlaces) {
	scopes := map[string]string{}
	for key, value := range point.Dimensions {
		if kind := scopeDimensions[strings.TrimPrefix(strings.ToLower(key), exportedLabel)]; kind != "" && strings.TrimSpace(value) != "" {
			// Two labels of one kind: the lesser name, so the order they are
			// read in does not matter.
			if value = strings.TrimSpace(value); scopes[kind] == "" || value < scopes[kind] {
				scopes[kind] = value
			}
		}
	}
	note := func(kind, value string, scopes map[string]string) {
		id := rca.InfrastructureNodeID(kind, value)
		if c.shared[id] || len(scopes) == 0 {
			return
		}
		known := c.scopes[id]
		if known == nil {
			if len(c.scopes) >= maxGraphScopedNodes {
				c.truncated = true
				return
			}
			known = map[string]string{}
			c.scopes[id] = known
		}
		for kind, value := range scopes {
			if known[kind] == "" {
				known[kind] = value
			} else if known[kind] != value {
				c.shared[id] = true
				delete(c.scopes, id)
				return
			}
		}
	}
	places.each(func(kind, value string) {
		if kind == rca.InfraHost && loopbackHost(value) {
			note(kind, value, map[string]string{"source": point.Source})
			return
		}
		note(kind, value, scopes)
	})
	if places.pod != "" && places.node != "" {
		note(rca.InfraNode, places.node, scopes)
	}
}

func loopbackHost(host string) bool {
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || ip != nil && ip.IsLoopback()
}

// countPlace adds a name to a set that stays within the bound of what a source
// is observed to name.
func countPlace(names map[string]bool, name string) map[string]bool {
	if name == "" || len(names) >= maxGraphObservedPerSource {
		return names
	}
	if names == nil {
		names = map[string]bool{}
	}
	names[name] = true
	return names
}

func infrastructureCount(o *rca.GraphObservation) int {
	n := 0
	for _, values := range o.Infrastructure {
		n += len(values)
	}
	return n
}

func (c *graphObservationCollector) list() []rca.GraphObservation {
	out := make([]rca.GraphObservation, 0, len(c.sources))
	for _, id := range slices.Sorted(maps.Keys(c.sources)) {
		out = append(out, *c.sources[id])
	}
	return out
}

// monitorEntityKey names the provider entity a point's entity ID refers to,
// in the form archiveGraphTopology gives that provider's entities.
func monitorEntityKey(provider, key, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if provider == monitorprovider.ProviderAppDynamics {
		return key + ":" + value
	}
	return value
}

// coverageProvider is the governed provider a monitor job's coverage
// describes, or "" when it is not one with topology.
func coverageProvider(coverage RunMonitorCoverage) string {
	switch {
	case coverage.Dynatrace != nil:
		return monitorprovider.ProviderDynatrace
	case coverage.PrometheusSelection != nil:
		return monitorprovider.ProviderPrometheus
	case coverage.Selection != nil:
		return monitorprovider.ProviderAppDynamics
	case coverage.Pack == monitorprovider.PackKubernetes:
		return monitorprovider.ProviderKubernetes
	}
	return ""
}

// infrastructureEntityTypes are the provider entity types where software
// runs: hosts, processes, containers, pods, nodes and queues.
var infrastructureEntityTypes = map[string]bool{
	"HOST": true, "PROCESS_GROUP_INSTANCE": true, "PROCESS": true, "CONTAINER": true, "CONTAINER_GROUP_INSTANCE": true,
	"KUBERNETES_NODE": true, "KUBERNETES_CLUSTER": true, "KUBERNETES_POD": true, "CLOUD_APPLICATION_INSTANCE": true,
	"K8S_POD": true, "K8S_NODE": true, "K8S_CLUSTER": true, "QUEUE": true, "MACHINE": true,
}

func infrastructureEntity(kind string) bool {
	return infrastructureEntityTypes[strings.ToUpper(strings.TrimSpace(kind))]
}

// dynatraceIDType is the entity type a Dynatrace ID's prefix names
// (PROCESS_GROUP_INSTANCE-1A2B), or "".
func dynatraceIDType(id string) string {
	if i := strings.LastIndex(id, "-"); i > 0 {
		return id[:i]
	}
	return ""
}

// normalizeRelation maps a provider relationship name to a graph relation
// and whether its ends must be swapped so the relation reads from caller to
// callee, from whole to part, or from software to where it runs.
func normalizeRelation(kind string) (string, bool) {
	k := strings.ToLower(strings.NewReplacer("_", "", ".", "", "-", "").Replace(kind))
	switch {
	case strings.Contains(k, "calledby"):
		return rca.RelationCalls, true
	case strings.Contains(k, "call"):
		return rca.RelationCalls, false
	case strings.HasPrefix(k, "runson"):
		return rca.RelationRunsOn, false
	case k == "runs" || strings.HasPrefix(k, "hosts"):
		return rca.RelationRunsOn, true
	case strings.HasPrefix(k, "isinstanceof"), strings.HasPrefix(k, "instanceof"), strings.HasPrefix(k, "belongsto"),
		strings.HasPrefix(k, "ispartof"), strings.HasPrefix(k, "partof"), strings.HasPrefix(k, "isprocessof"), strings.HasPrefix(k, "ischildof"):
		return rca.RelationContains, true
	case strings.HasPrefix(k, "contains"), strings.HasPrefix(k, "has"), strings.HasPrefix(k, "isparentof"):
		return rca.RelationContains, false
	}
	return "", false
}

// archiveGraphTopology turns the archived monitor jobs' topology into graph
// sources, entities and provider relations.
func archiveGraphTopology(manifest *RunArchiveManifest) ([]rca.GraphSource, []rca.GraphEntity, []rca.GraphRelation) {
	var sources []rca.GraphSource
	var entities []rca.GraphEntity
	var relations []rca.GraphRelation
	relate := func(provider, source, kind, from, to, fromType, toType string) {
		relation, reversed := normalizeRelation(kind)
		if relation == "" || from == "" || to == "" {
			return
		}
		// A classic relationship end names only an ID, whose prefix is its type.
		fromType, toType = firstNonEmpty(fromType, dynatraceIDType(from)), firstNonEmpty(toType, dynatraceIDType(to))
		if reversed {
			from, to, fromType, toType = to, from, toType, fromType
		}
		relations = append(relations, rca.GraphRelation{Provider: provider, SourceID: source, Kind: relation, From: from, To: to, FromType: fromType, ToType: toType,
			FromInfrastructure: infrastructureEntity(fromType), ToInfrastructure: infrastructureEntity(toType)})
	}
	for _, coverage := range manifest.MonitorCoverage {
		provider := coverageProvider(coverage)
		if coverage.SourceID != "" {
			sources = append(sources, rca.GraphSource{ID: coverage.SourceID, Provider: provider, Label: coverage.SourceName})
		}
		if provider == "" {
			continue
		}
		for _, e := range coverage.Topology {
			switch provider {
			case monitorprovider.ProviderDynatrace:
				if e.Type == "relationship" {
					relate(provider, coverage.SourceID, e.Name, e.EntityIDs["source_id"], e.EntityIDs["target_id"], e.EntityIDs["source_type"], e.EntityIDs["target_type"])
					continue
				}
				if e.ID == "" {
					continue
				}
				entity := rca.GraphEntity{Provider: provider, SourceID: coverage.SourceID, ID: e.ID, Name: e.Name, Type: e.Type, Infrastructure: infrastructureEntity(e.Type)}
				// Smartscape entities keep their classic ID, which points and
				// classic relationships use.
				if classic := e.EntityIDs["classic_id"]; classic != "" && classic != e.ID {
					entity.Aliases = []string{classic}
				}
				entities = append(entities, entity)
				// Classic entities carry their relationships as from.<kind>.<n>
				// and to.<kind>.<n> entity IDs.
				for _, key := range slices.Sorted(maps.Keys(e.EntityIDs)) {
					parts := strings.SplitN(key, ".", 3)
					if len(parts) != 3 {
						continue
					}
					switch parts[0] {
					case "from":
						relate(provider, coverage.SourceID, parts[1], e.ID, e.EntityIDs[key], e.Type, "")
					case "to":
						relate(provider, coverage.SourceID, parts[1], e.EntityIDs[key], e.ID, "", e.Type)
					}
				}
			case monitorprovider.ProviderAppDynamics:
				if e.ID == "" || e.Type == "" {
					continue
				}
				// AppDynamics IDs are unique per entity type.
				parent := ""
				switch e.Type {
				case "node", "business_transaction":
					if tier := firstNonEmpty(e.EntityIDs["tier"], e.ParentID); tier != "" {
						parent = "tier:" + tier
					}
				case "tier":
					if application := firstNonEmpty(e.EntityIDs["application"], e.ParentID); application != "" {
						parent = "application:" + application
					}
				}
				entities = append(entities, rca.GraphEntity{Provider: provider, SourceID: coverage.SourceID, ID: e.Type + ":" + e.ID, Name: e.Name, Type: e.Type, ParentID: parent, Infrastructure: infrastructureEntity(e.Type)})
			}
		}
	}
	return sources, entities, relations
}

// archiveGraphInput gathers a run's frozen graph evidence. bindings are the
// dependencies its monitor sources were bound to.
func archiveGraphInput(manifest *RunArchiveManifest, calls *graphCallCollector, observations *graphObservationCollector, mappings []rca.GraphMapping, bindings map[string]string) rca.GraphInput {
	input := rca.GraphInput{Calls: calls.list(), Nested: calls.nestings(), CallsIncomplete: calls.incomplete() || calls.truncated, Observations: observations.list(), SharedNames: slices.Sorted(maps.Keys(observations.shared))}
	input.Mappings = aliasDatabaseMappings(mappings, input.Calls)
	input.Sources, input.Entities, input.Relations = archiveGraphTopology(manifest)
	for i := range input.Sources {
		if service := bindings[input.Sources[i].ID]; service != "" {
			// A binding to a database's driver is one to its host, as a decision is.
			alias := aliasDatabaseMappings([]rca.GraphMapping{{Dependency: service}}, input.Calls)
			input.Sources[i].Service = alias[len(alias)-1].Dependency
		}
	}
	if calls.incomplete() {
		input.Limitations = append(input.Limitations, rca.Limitation{Code: limitationCallMembershipIncomplete, Detail: "some rows name no VUser, or were too many to follow, so which transaction made every call is not known and no dependency was ruled out for one"})
	}
	if calls.truncated || observations.truncated {
		input.Limitations = append(input.Limitations, rca.Limitation{Code: limitationGraphEvidenceCut, Detail: "the run's distinct calls or a source's observed entities exceeded their bounds"})
	}
	return input
}
