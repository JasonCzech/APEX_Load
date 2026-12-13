package api

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/kubeops"
	"golang.org/x/sync/singleflight"
)

// nodeZoneLabels are the node labels that name a Kubernetes zone, newest first.
var nodeZoneLabels = []string{"topology.kubernetes.io/zone", "failure-domain.beta.kubernetes.io/zone"}

const (
	nodeZoneCacheTTL        = time.Minute
	nodeZoneFailureCacheTTL = 5 * time.Minute
	nodeZoneProbeTimeout    = 5 * time.Second
	// nodeZoneWaitTimeout bounds how long a start or evacuation waits for a
	// node list; a slower list still finishes and fills the cache.
	nodeZoneWaitTimeout = time.Second
)

// GeneratorNodeLister lists cluster nodes; the controller's Kubernetes client
// (KubeRestarter) provides it when it may read nodes.
type GeneratorNodeLister interface {
	ListNodes(context.Context, string) ([]kubeops.NodeRef, error)
}

// nodeZoneCache maps node names to zones from one cluster-wide node list. It
// needs the opt-in node-read ClusterRole (deployments/k8s/*/node-read.optional.yaml);
// without it every zone is unknown and the refusal is cached for
// nodeZoneFailureCacheTTL, so a default install does not keep asking.
type nodeZoneCache struct {
	mu        sync.Mutex
	zones     map[string]string
	expiresAt time.Time
	lists     singleflight.Group
}

// generatorNodeZone returns the zone of the named node, or "" when it is
// unknown (no node read access, no such node, or no zone label). One list
// answers every node until it expires, including nodes it did not name; the
// list itself runs outside the lock and is shared by concurrent callers.
func (s *Server) generatorNodeZone(ctx context.Context, node string) string {
	node = strings.TrimSpace(node)
	if s == nil || node == "" {
		return ""
	}
	lister, ok := s.kubeRestarter.(GeneratorNodeLister)
	if !ok {
		return ""
	}
	s.nodeZones.mu.Lock()
	if time.Now().Before(s.nodeZones.expiresAt) {
		zone := s.nodeZones.zones[node]
		s.nodeZones.mu.Unlock()
		return zone
	}
	s.nodeZones.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	result := s.nodeZones.lists.DoChan("nodes", func() (any, error) {
		probe, cancel := context.WithTimeout(context.Background(), nodeZoneProbeTimeout)
		defer cancel()
		nodes, err := lister.ListNodes(probe, "")
		s.nodeZones.mu.Lock()
		defer s.nodeZones.mu.Unlock()
		if err != nil {
			s.nodeZones.zones, s.nodeZones.expiresAt = nil, time.Now().Add(nodeZoneFailureCacheTTL)
			return nil, err
		}
		zones := make(map[string]string, len(nodes))
		for _, n := range nodes {
			zones[n.Name] = nodeZone(n.Labels)
		}
		s.nodeZones.zones, s.nodeZones.expiresAt = zones, time.Now().Add(nodeZoneCacheTTL)
		return nil, nil
	})
	wait := time.NewTimer(nodeZoneWaitTimeout)
	defer wait.Stop()
	select {
	case <-result:
	case <-wait.C:
		return ""
	case <-ctx.Done():
		return ""
	}
	s.nodeZones.mu.Lock()
	defer s.nodeZones.mu.Unlock()
	return s.nodeZones.zones[node]
}

func nodeZone(labels map[string]string) string {
	for _, key := range nodeZoneLabels {
		if zone := strings.TrimSpace(labels[key]); zone != "" {
			return zone
		}
	}
	return ""
}
