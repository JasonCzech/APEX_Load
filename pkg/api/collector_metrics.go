package api

// Collector heartbeat + metric-pack ingestion. A registered monitoring collector
// agent authenticates with its own token (hashed, compared in constant time — the
// GitHub-webhook public-route precedent: registered without the RBAC auth
// middleware, verified in-handler) and pushes health + scoped metric packs. The
// latest snapshot per collector is held in memory (live state, like running-test
// metrics — not persisted) and broadcast to the live-monitoring WebSocket feed;
// only health + last-seen are persisted on the collector row.

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/collectoragent"
)

// collectorStaleAfter is the freshness window after which a collector's latest
// snapshot is reported stale (≈ a few missed heartbeats at a typical interval).
const collectorStaleAfter = 90 * time.Second
const collectorSnapshotRetention = 10 * time.Minute

// Heartbeat ingest bounds. The heartbeat route is collector-token authenticated
// in-handler and not in the RBAC catalog, so these caps (not the 128 MiB global
// backstop) bound what a single collector can push and pin in memory.
const (
	maxCollectorHeartbeatBytes = 256 << 10 // 256 KiB request body
	maxCollectorPacks          = 64        // packs per heartbeat
	maxCollectorSamplesPerPack = 512       // samples per pack
)

// collectorMetricPack is one scoped metric pack pushed by a collector agent.
type collectorMetricPack struct {
	Pack           string                             `json:"pack"`
	Timestamp      time.Time                          `json:"timestamp"`
	Samples        map[string]float64                 `json:"samples"`
	SampleMetadata map[string]collectorSampleMetadata `json:"sample_metadata,omitempty"`
	SkippedSamples int                                `json:"skipped_samples,omitempty"`
}

type collectorSampleMetadata struct {
	Kind      string     `json:"kind"`
	Timestamp *time.Time `json:"timestamp,omitempty"`
}

// collectorMetricSnapshot is the latest heartbeat payload for a collector.
type collectorMetricSnapshot struct {
	CollectorID string                `json:"collector_id"`
	ProjectID   string                `json:"project_id,omitempty"`
	Health      string                `json:"health"`
	ReceivedAt  time.Time             `json:"received_at"`
	Packs       []collectorMetricPack `json:"packs"`
}

// collectorMetricStore holds the latest snapshot per collector in memory.
type collectorMetricStore struct {
	mu        sync.RWMutex
	snapshots map[string]collectorMetricSnapshot
}

func newCollectorMetricStore() *collectorMetricStore {
	return &collectorMetricStore{snapshots: make(map[string]collectorMetricSnapshot)}
}

func (c *collectorMetricStore) put(snap collectorMetricSnapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cutoff := snap.ReceivedAt.Add(-collectorSnapshotRetention)
	for id, existing := range c.snapshots {
		if existing.ReceivedAt.Before(cutoff) {
			delete(c.snapshots, id)
		}
	}
	c.snapshots[snap.CollectorID] = snap
}

func (c *collectorMetricStore) get(id string) (collectorMetricSnapshot, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	snap, ok := c.snapshots[id]
	return snap, ok
}

func (c *collectorMetricStore) delete(id string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.snapshots, id)
}

func (c *collectorMetricStore) putWithCache(ctx context.Context, cache CacheBackend, snap collectorMetricSnapshot) {
	c.put(snap)
	if cache == nil {
		return
	}
	payload, err := json.Marshal(snap)
	if err != nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	writeCtx, cancel := context.WithTimeout(ctx, defaultCacheWriteTimeout)
	defer cancel()
	if err := cache.SetCollectorSnapshot(writeCtx, snap.CollectorID, payload, collectorSnapshotRetention); err != nil {
		logCacheUnavailable("collector_metrics:write", "shared cache collector snapshot write unavailable; kept in local memory", "collector_id", snap.CollectorID, "err", err)
	}
}

func (c *collectorMetricStore) getWithCache(ctx context.Context, cache CacheBackend, id string) (collectorMetricSnapshot, bool) {
	localSnap, localOK := c.get(id)
	if cache != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		readCtx, cancel := context.WithTimeout(ctx, defaultCacheWriteTimeout)
		payload, ok, err := cache.GetCollectorSnapshot(readCtx, id)
		cancel()
		if err != nil {
			logCacheUnavailable("collector_metrics:read", "shared cache collector snapshot read unavailable; reading local snapshot", "collector_id", id, "err", err)
		} else if ok {
			var snap collectorMetricSnapshot
			if unmarshalErr := json.Unmarshal(payload, &snap); unmarshalErr == nil {
				if localOK && localSnap.ReceivedAt.After(snap.ReceivedAt) {
					return localSnap, true
				}
				return snap, true
			}
		}
	}
	return localSnap, localOK
}

func (c *collectorMetricStore) deleteWithCache(ctx context.Context, cache CacheBackend, id string) {
	c.delete(id)
	if cache == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	delCtx, cancel := context.WithTimeout(ctx, defaultCacheWriteTimeout)
	defer cancel()
	if err := cache.DeleteCollectorSnapshot(delCtx, id); err != nil {
		logCacheUnavailable("collector_metrics:delete", "shared cache collector snapshot delete unavailable", "collector_id", id, "err", err)
	}
}

type collectorHeartbeatRequest struct {
	Health string                `json:"health,omitempty"`
	Packs  []collectorMetricPack `json:"packs,omitempty"`
}

// handleCollectorHeartbeat ingests a collector agent's heartbeat: it verifies the
// collector token, records health + last-seen, accepts in-scope metric packs, and
// routes the latest snapshot to live monitoring. Registered WITHOUT the RBAC auth
// middleware (collector-token authenticated in-handler).
func (s *Server) handleCollectorHeartbeat(w http.ResponseWriter, r *http.Request) {
	// Taken first so the collector's four-timestamp offset excludes only this
	// handler's own work, which the reply's two stamps bracket.
	clockReceived := time.Now()
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	collector, ok := s.loadMonitoringCollector(w, r)
	if !ok {
		return
	}
	token := extractAPIKey(r)
	if token == "" || subtle.ConstantTimeCompare([]byte(hashAPIKey(token)), []byte(collector.TokenHash)) != 1 {
		writeError(w, http.StatusUnauthorized, "invalid collector token")
		return
	}

	// This route is not in the RBAC catalog, so it inherits the 128 MiB global
	// body backstop. Heartbeats are tiny — cap the body explicitly so a holder of
	// one valid collector token cannot pin a large allocation in the controller.
	r.Body = http.MaxBytesReader(w, r.Body, maxCollectorHeartbeatBytes)
	var req collectorHeartbeatRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if len(req.Packs) > maxCollectorPacks {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("too many metric packs (max %d)", maxCollectorPacks))
		return
	}
	health := strings.TrimSpace(req.Health)
	if health == "" {
		health = "healthy"
	}
	if !validCollectorHealth(health) {
		writeError(w, http.StatusBadRequest, "health must be healthy, degraded, or unreachable")
		return
	}

	// Scope enforcement: every pushed pack must be in the collector's allow-list.
	allowed := make(map[string]struct{}, len(collector.AllowedMetricPacks))
	for _, p := range collector.AllowedMetricPacks {
		allowed[p] = struct{}{}
	}
	now := time.Now().UTC()
	packs := make([]collectorMetricPack, 0, len(req.Packs))
	accepted := make([]string, 0, len(req.Packs))
	seenPacks := make(map[string]bool)
	for _, p := range req.Packs {
		name := strings.TrimSpace(p.Pack)
		if name == "" {
			continue
		}
		if _, ok := allowed[name]; !ok {
			writeError(w, http.StatusUnprocessableEntity, "metric pack not allowed for this collector: "+name)
			return
		}
		if len(p.Samples) > maxCollectorSamplesPerPack {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("metric pack %q has too many samples (max %d)", name, maxCollectorSamplesPerPack))
			return
		}
		if seenPacks[name] {
			writeError(w, http.StatusBadRequest, "duplicate metric pack")
			return
		}
		seenPacks[name] = true
		if err := validateCollectorSampleMetadata(p); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if p.SkippedSamples > 0 && health == "healthy" {
			health = "degraded"
		}
		ts := p.Timestamp
		if ts.IsZero() {
			ts = now
		}
		p.Pack, p.Timestamp = name, ts
		packs = append(packs, p)
		accepted = append(accepted, name)
	}

	if err := s.store.UpdateMonitoringCollectorHealth(collector.ID, health, now); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to record heartbeat")
		return
	}
	snap := collectorMetricSnapshot{
		CollectorID: collector.ID,
		ProjectID:   normalizeProjectID(collector.ProjectID),
		Health:      health,
		ReceivedAt:  now,
		Packs:       packs,
	}
	s.collectorMetrics.putWithCache(r.Context(), s.cache, snap)
	s.broadcastCollectorHeartbeat(snap, accepted)
	w.Header().Set(collectoragent.ClockReceivedHeader, strconv.FormatInt(clockReceived.UnixNano(), 10))
	w.Header().Set(collectoragent.ClockSentHeader, strconv.FormatInt(time.Now().UnixNano(), 10))
	// Heartbeats are high-frequency telemetry, not audited (would flood the log).
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "accepted",
		"health":         health,
		"accepted_packs": accepted,
		"received_at":    now,
	})
}

// handleGetCollectorMetrics returns the latest ingested snapshot for a collector
// (RBAC: project viewers). Returns a pending/stale placeholder before the first
// heartbeat.
func (s *Server) handleGetCollectorMetrics(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	collector, ok := s.loadMonitoringCollector(w, r)
	if !ok {
		return
	}
	snap, ok := s.collectorMetrics.getWithCache(r.Context(), s.cache, collector.ID)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"collector_id":           collector.ID,
			"project_id":             normalizeProjectID(collector.ProjectID),
			"health":                 collector.Health,
			"packs":                  []collectorMetricPack{},
			"metric_points":          []analysis.MetricPoint{},
			"metric_points_coverage": collectorPointCoverage{},
			"stale":                  true,
			"pending":                true,
		})
		return
	}
	now := time.Now().UTC()
	age := now.Sub(snap.ReceivedAt)
	points, coverage := collectorSnapshotMetricPoints(snap, now)
	writeJSON(w, http.StatusOK, map[string]any{
		"collector_id":           snap.CollectorID,
		"project_id":             snap.ProjectID,
		"health":                 snap.Health,
		"received_at":            snap.ReceivedAt,
		"age_seconds":            int(age.Seconds()),
		"stale":                  age > collectorStaleAfter,
		"packs":                  snap.Packs,
		"metric_points":          points,
		"metric_points_coverage": coverage,
	})
}

func validateCollectorSampleMetadata(pack collectorMetricPack) error {
	if len(pack.SampleMetadata) > len(pack.Samples) || pack.SkippedSamples < 0 || pack.SkippedSamples > 1<<20 {
		return fmt.Errorf("invalid collector sample metadata bounds")
	}
	for name, metadata := range pack.SampleMetadata {
		if _, ok := pack.Samples[name]; !ok {
			return fmt.Errorf("metadata must refer to a supplied sample")
		}
		switch metadata.Kind {
		case analysis.KindUnknown, analysis.KindGauge, analysis.KindCounter, analysis.KindHistogram, analysis.KindSummary, analysis.KindObservation:
		default:
			return fmt.Errorf("invalid collector sample kind")
		}
		if metadata.Timestamp != nil && metadata.Timestamp.IsZero() {
			return fmt.Errorf("sample timestamp must be nonzero")
		}
	}
	return nil
}

type collectorPointCoverage struct {
	Returned      int `json:"returned"`
	Omitted       int `json:"omitted"`
	Invalid       int `json:"invalid"`
	SourceSkipped int `json:"source_skipped"`
}

// collectorSnapshotMetricPoints exposes a bounded live projection. No run
// association is inferred from project membership. Omitted/invalid evidence is
// counted explicitly; collection identity and source timestamps are retained.
func collectorSnapshotMetricPoints(snap collectorMetricSnapshot, now time.Time) ([]analysis.MetricPoint, collectorPointCoverage) {
	const maxPreviewPoints = 512
	points := make([]analysis.MetricPoint, 0, maxPreviewPoints)
	coverage := collectorPointCoverage{}
	for _, pack := range snap.Packs {
		coverage.SourceSkipped += pack.SkippedSamples
		keys := make([]string, 0, len(pack.Samples))
		for key := range pack.Samples {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			value := pack.Samples[key]
			kind, at := analysis.KindUnknown, pack.Timestamp
			if pack.Pack == "linux-hosts" || pack.Pack == "go-runtime" {
				kind = analysis.KindGauge
			}
			if metadata, ok := pack.SampleMetadata[key]; ok {
				kind = metadata.Kind
				if metadata.Timestamp != nil {
					at = *metadata.Timestamp
				}
			}
			quality := analysis.QualityValid
			if at.After(snap.ReceivedAt.Add(30 * time.Second)) {
				quality = analysis.QualityClockSkewed
			} else if now.Sub(snap.ReceivedAt) > collectorStaleAfter || now.Sub(at) > collectorStaleAfter || snap.ReceivedAt.Sub(at) > collectorStaleAfter {
				quality = analysis.QualityStale
			}
			point := analysis.MetricPoint{
				SchemaVersion: analysis.SchemaVersion, ProjectID: snap.ProjectID,
				Source: pack.Pack, TimestampUTC: at.UTC(), ReceivedAt: snap.ReceivedAt.UTC(),
				Dimensions: map[string]string{"collector_id": snap.CollectorID},
				MetricName: key, Kind: kind, Value: &value, Quality: quality,
			}
			if point.Validate() != nil {
				coverage.Invalid++
				continue
			}
			if len(points) == maxPreviewPoints {
				coverage.Omitted++
				continue
			}
			points = append(points, point)
		}
	}
	coverage.Returned = len(points)
	return points, coverage
}

func (s *Server) broadcastCollectorHeartbeat(snap collectorMetricSnapshot, packs []string) {
	if s.hub == nil {
		return
	}
	s.hub.BroadcastJSON(map[string]any{
		"type":         "monitoring_collector_heartbeat",
		"collector_id": snap.CollectorID,
		"project_id":   snap.ProjectID,
		"health":       snap.Health,
		"packs":        packs,
		"received_at":  snap.ReceivedAt,
		"timestamp":    time.Now(),
	})
}
