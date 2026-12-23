package api

import (
	"maps"
	"slices"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/rca"
)

// maxProviderSeriesNodes bounds the graph nodes one provider series names.
const maxProviderSeriesNodes = 16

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
	if len(nodes) > maxProviderSeriesNodes {
		nodes = nodes[:maxProviderSeriesNodes]
	}
	return nodes
}

// addSeriesNodes merges a later point's nodes into a series, within bounds.
func addSeriesNodes(nodes []string, more []string) []string {
	for _, n := range more {
		if len(nodes) >= maxProviderSeriesNodes {
			break
		}
		if !slices.Contains(nodes, n) {
			nodes = append(nodes, n)
		}
	}
	return nodes
}
