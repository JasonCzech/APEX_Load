package api

import (
	"fmt"
	"maps"
	"slices"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/rca"
)

// maxProviderSeriesNodes bounds the graph nodes one provider series names. One
// more is kept while they are collected, by which boundSeriesNodes knows that
// there were more.
const maxProviderSeriesNodes = 32

// boundSeriesNodes keeps each series within its nodes and says of how many some
// were left out: what a series measures beyond them is not known to be connected
// to a symptom.
func boundSeriesNodes(series []rca.Series) []rca.Limitation {
	cut := 0
	for i := range series {
		if s := &series[i]; len(s.Nodes) > maxProviderSeriesNodes {
			s.Nodes = slices.Clone(s.Nodes[:maxProviderSeriesNodes])
			cut++
		}
	}
	if cut == 0 {
		return nil
	}
	return []rca.Limitation{{Code: rca.LimitationGraphTruncated, Detail: fmt.Sprintf("%d provider series measure more than %d entities, pods and nodes each; only the first %d of each connect it to the run's dependencies, so a cause among the others may be ranked as unconnected", cut, maxProviderSeriesNodes, maxProviderSeriesNodes)}}
}

// pointNodes are the graph nodes a provider point measures: the entities it
// names and the infrastructure in its dimensions. A collector's point names no
// entity, and its Host is the collector that sent it, never a node.
func pointNodes(point analysis.MetricPoint) []string {
	var nodes []string
	if point.Provider != nil {
		for _, key := range slices.Sorted(maps.Keys(point.Provider.EntityIDs)) {
			if key == providerSeriesEntityKey {
				continue
			}
			if id := monitorEntityKey(point.Provider.Name, key, point.Provider.EntityIDs[key]); id != "" {
				nodes = append(nodes, rca.EntityNodeID(point.Provider.Name, id))
			}
		}
	}
	placesOf(point.Dimensions).each(func(kind, value string) {
		nodes = append(nodes, rca.InfrastructureNodeID(kind, value))
	})
	if len(nodes) > maxProviderSeriesNodes+1 {
		nodes = nodes[:maxProviderSeriesNodes+1]
	}
	return nodes
}

// addSeriesNodes merges a later point's nodes into a series, within bounds.
func addSeriesNodes(nodes []string, more []string) []string {
	for _, n := range more {
		if len(nodes) > maxProviderSeriesNodes {
			break
		}
		if !slices.Contains(nodes, n) {
			nodes = append(nodes, n)
		}
	}
	return nodes
}
