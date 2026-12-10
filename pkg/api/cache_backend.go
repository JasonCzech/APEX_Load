package api

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/recordbridge"
	"github.com/redis/go-redis/v9"
)

const (
	cacheBackendMemory = "memory"
	cacheBackendRedis  = "redis"
	cacheBackendValkey = "valkey"

	defaultRedisKeyPrefix       = "apexload"
	defaultCacheProbeTimeout    = 2 * time.Second
	defaultCacheWriteTimeout    = 500 * time.Millisecond
	defaultRunSnapshotTTL       = 10 * time.Minute
	defaultGeneratorSnapshotTTL = 30 * time.Second
	defaultFanoutChannel        = "telemetry:fanout"
)

type CacheBackendInfo struct {
	Backend       string        `json:"backend"`
	KeyPrefix     string        `json:"key_prefix,omitempty"`
	RedisURLSet   bool          `json:"redis_url_set,omitempty"`
	TLSEnabled    bool          `json:"tls_enabled,omitempty"`
	Timeout       time.Duration `json:"timeout,omitempty"`
	ConfigError   string        `json:"config_error,omitempty"`
	FanoutChannel string        `json:"fanout_channel,omitempty"`
	// Endpoint is the credential-free scheme://host:port of a remote (Redis/Valkey)
	// backend, suitable for logging and operator-facing readiness details.
	Endpoint string `json:"endpoint,omitempty"`
}

// cacheBackendIsRemote reports whether a backend is a remote, Redis-wire-compatible
// store (Redis or Valkey) — the backends that support cross-controller fanout.
// An unreachable one degrades readiness; it does not fail it (HA-08).
func cacheBackendIsRemote(backend string) bool {
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case cacheBackendRedis, cacheBackendValkey:
		return true
	default:
		return false
	}
}

type RunLiveStateSnapshot struct {
	TestID                         string                                  `json:"test_id"`
	TestName                       string                                  `json:"test_name"`
	ProjectID                      string                                  `json:"project_id,omitempty"`
	Status                         string                                  `json:"status"`
	UpdatedAt                      time.Time                               `json:"updated_at"`
	StartedAt                      *time.Time                              `json:"started_at,omitempty"`
	EndedAt                        *time.Time                              `json:"ended_at,omitempty"`
	LiveMetrics                    *LiveMetrics                            `json:"live_metrics,omitempty"`
	ProvisionalBrowserIntelligence *ProvisionalBrowserIntelligenceSnapshot `json:"provisional_browser_intelligence,omitempty"`
	HistoryPoints                  int                                     `json:"history_points"`
}

type LiveStateStore interface {
	SetRunSnapshot(ctx context.Context, snapshot RunLiveStateSnapshot, ttl time.Duration) error
	GetRunSnapshot(ctx context.Context, testID string) (*RunLiveStateSnapshot, error)
	SetGeneratorInventory(ctx context.Context, generators []GeneratorInventoryEntry, ttl time.Duration) error
	GetGeneratorInventory(ctx context.Context) ([]GeneratorInventoryEntry, error)
}

type slotGeneratorInventoryStore interface {
	SetSlotGeneratorInventory(ctx context.Context, slot int, generators []GeneratorInventoryEntry, ttl time.Duration) error
	GetSlotGeneratorInventory(ctx context.Context, slot int) ([]GeneratorInventoryEntry, error)
}

type IdempotencyStore interface {
	ReserveIdempotencyKey(ctx context.Context, key, ownerToken string, ttl time.Duration) (bool, error)
	ReleaseIdempotencyKey(ctx context.Context, key, ownerToken string) (bool, error)
}

// AtomicValueStore provides a cross-controller load-or-store operation. The
// first caller stores value for ttl; every concurrent or later caller receives
// the exact stored value until it expires. Implementations must perform the
// read and conditional write atomically.
type AtomicValueStore interface {
	LoadOrStoreValue(ctx context.Context, key string, value []byte, ttl time.Duration) (actual []byte, loaded bool, err error)
}

type RateLimitStore interface {
	AllowRateLimit(ctx context.Context, key string, limit int, window time.Duration) (bool, int, error)
}

type FanoutSubscription interface {
	Messages() <-chan []byte
	Close() error
}

type FanoutBus interface {
	Publish(ctx context.Context, channel string, payload []byte) error
	Subscribe(ctx context.Context, channel string) (FanoutSubscription, error)
}

type CollectorSnapshotCache interface {
	SetCollectorSnapshot(ctx context.Context, collectorID string, payload []byte, ttl time.Duration) error
	GetCollectorSnapshot(ctx context.Context, collectorID string) ([]byte, bool, error)
	DeleteCollectorSnapshot(ctx context.Context, collectorID string) error
}

type AIAgentLimitStore interface {
	AcquireAIAgentSlot(ctx context.Context, actorKey string, maxGlobal, maxActor, ratePerMin int, rateWindow, slotTTL time.Duration) (leaseToken string, limitStatus int, limitReason string, err error)
	ReleaseAIAgentSlot(ctx context.Context, actorKey, leaseToken string) error
}

type CacheBackend interface {
	LiveStateStore
	IdempotencyStore
	AtomicValueStore
	RateLimitStore
	FanoutBus
	CollectorSnapshotCache
	AIAgentLimitStore
	Ping(ctx context.Context) error
	Info() CacheBackendInfo
	Close() error
}

type cacheRuntimeConfig struct {
	Backend       string
	RedisURL      string
	KeyPrefix     string
	TLSEnabled    bool
	Timeout       time.Duration
	DialTimeout   time.Duration
	ReadTimeout   time.Duration
	WriteTimeout  time.Duration
	FanoutChannel string
}

func NewCacheBackendFromEnv() (CacheBackend, error) {
	return newCacheBackend(cacheRuntimeConfigFromEnv())
}

// ValidateRemoteCacheStartupFromEnv verifies that a remote cache backend
// (redis or valkey) is configured and parses cleanly without falling back to
// an unavailable cache backend.
func ValidateRemoteCacheStartupFromEnv() error {
	cfg := cacheRuntimeConfigFromEnv()
	if cfg.Backend != cacheBackendRedis && cfg.Backend != cacheBackendValkey {
		return fmt.Errorf("APEXLOAD_CONTROLLER_SCALE_OUT=true requires APEXLOAD_CACHE_BACKEND=redis or valkey (got %q)", cfg.Backend)
	}
	backend, err := newCacheBackend(cfg)
	if err != nil {
		return err
	}
	if !cacheBackendIsRemote(backend.Info().Backend) {
		_ = backend.Close()
		return fmt.Errorf("cache backend %q is not remote", backend.Info().Backend)
	}
	return backend.Close()
}

func configuredCacheBackend() CacheBackend {
	backend, err := NewCacheBackendFromEnv()
	if err != nil {
		cfg := cacheRuntimeConfigFromEnv()
		safeErr := safeCacheConfigurationError(cfg)
		return &unavailableCacheBackend{
			info: CacheBackendInfo{
				Backend:       cfg.Backend,
				KeyPrefix:     cfg.KeyPrefix,
				RedisURLSet:   strings.TrimSpace(cfg.RedisURL) != "",
				TLSEnabled:    cfg.TLSEnabled,
				Timeout:       cfg.Timeout,
				ConfigError:   safeErr.Error(),
				FanoutChannel: cfg.FanoutChannel,
			},
			err: safeErr,
		}
	}
	return backend
}

func safeCacheConfigurationError(cfg cacheRuntimeConfig) error {
	switch cfg.Backend {
	case cacheBackendRedis, cacheBackendValkey:
		if strings.TrimSpace(cfg.RedisURL) == "" {
			return errors.New("remote cache URL is not configured")
		}
		return errors.New("remote cache configuration is invalid")
	default:
		return errors.New("cache backend configuration is invalid")
	}
}

func newCacheBackend(cfg cacheRuntimeConfig) (CacheBackend, error) {
	switch cfg.Backend {
	case "", cacheBackendMemory:
		if cfg.KeyPrefix == "" {
			cfg.KeyPrefix = defaultRedisKeyPrefix
		}
		return newMemoryCacheBackend(cfg), nil
	case cacheBackendRedis, cacheBackendValkey:
		if strings.TrimSpace(cfg.RedisURL) == "" {
			return nil, fmt.Errorf("cache backend %s requires APEXLOAD_REDIS_URL", cfg.Backend)
		}
		return newRedisCacheBackend(cfg)
	default:
		return nil, fmt.Errorf("unsupported cache backend %q", cfg.Backend)
	}
}

func cacheRuntimeConfigFromEnv() cacheRuntimeConfig {
	backend := strings.ToLower(strings.TrimSpace(os.Getenv("APEXLOAD_CACHE_BACKEND")))
	if backend == "" {
		backend = cacheBackendMemory
	}
	timeout := firstConfiguredDuration(defaultCacheProbeTimeout,
		"APEXLOAD_REDIS_TIMEOUT",
		"APEXLOAD_REDIS_TIMEOUT_SECONDS",
	)
	defaultPrefix := defaultCacheKeyPrefixFromEnv()
	cfg := cacheRuntimeConfig{
		Backend:       backend,
		RedisURL:      strings.TrimSpace(os.Getenv("APEXLOAD_REDIS_URL")),
		KeyPrefix:     cleanCacheKeyPart(firstNonEmpty(os.Getenv("APEXLOAD_REDIS_KEY_PREFIX"), defaultPrefix)),
		TLSEnabled:    envBool("APEXLOAD_REDIS_TLS"),
		Timeout:       timeout,
		DialTimeout:   firstConfiguredDuration(timeout, "APEXLOAD_REDIS_DIAL_TIMEOUT", "APEXLOAD_REDIS_DIAL_TIMEOUT_SECONDS"),
		ReadTimeout:   firstConfiguredDuration(timeout, "APEXLOAD_REDIS_READ_TIMEOUT", "APEXLOAD_REDIS_READ_TIMEOUT_SECONDS"),
		WriteTimeout:  firstConfiguredDuration(timeout, "APEXLOAD_REDIS_WRITE_TIMEOUT", "APEXLOAD_REDIS_WRITE_TIMEOUT_SECONDS"),
		FanoutChannel: cleanCacheKeyPart(firstNonEmpty(os.Getenv("APEXLOAD_REDIS_FANOUT_CHANNEL"), defaultFanoutChannel)),
	}
	if cfg.KeyPrefix == "" {
		cfg.KeyPrefix = defaultPrefix
	}
	if cfg.FanoutChannel == "" {
		cfg.FanoutChannel = defaultFanoutChannel
	}
	return cfg
}

func defaultCacheKeyPrefixFromEnv() string {
	if inst := cleanCacheKeyPart(os.Getenv("APEXLOAD_INSTALLATION_ID")); inst != "" {
		return cleanCacheKeyPart(defaultRedisKeyPrefix + ":" + inst)
	}
	for _, envName := range []string{"APEXLOAD_NAMESPACE", "POD_NAMESPACE", "KUBERNETES_NAMESPACE"} {
		if ns := cleanCacheKeyPart(os.Getenv(envName)); ns != "" {
			return cleanCacheKeyPart(defaultRedisKeyPrefix + ":" + ns)
		}
	}
	for _, dsnEnv := range []string{"APEXLOAD_POSTGRES_URL", "APEXLOAD_POSTGRES_DSN", "APEXLOAD_DATABASE_URL", "DATABASE_URL"} {
		if raw := strings.TrimSpace(os.Getenv(dsnEnv)); raw != "" {
			fingerprintInput := raw
			if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
				fingerprintInput = strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + u.Path
			}
			sum := sha256.Sum256([]byte("dsn:" + fingerprintInput))
			return defaultRedisKeyPrefix + ":" + hex.EncodeToString(sum[:6])
		}
	}
	for _, pathEnv := range []string{"APEXLOAD_DB_PATH", "APEXLOAD_STORAGE_PATH"} {
		if p := strings.TrimSpace(os.Getenv(pathEnv)); p != "" {
			sum := sha256.Sum256([]byte("path:" + p))
			return defaultRedisKeyPrefix + ":" + hex.EncodeToString(sum[:6])
		}
	}
	return defaultRedisKeyPrefix
}

func firstConfiguredDuration(fallback time.Duration, names ...string) time.Duration {
	return recordbridge.FirstConfiguredDuration(fallback, names...)
}

func envBool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "y", "on":
		return true
	default:
		return false
	}
}

func cleanCacheKeyPart(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, ":/")
	value = strings.ReplaceAll(value, " ", "_")
	return value
}

func cacheReadinessDetails(info CacheBackendInfo) map[string]any {
	details := map[string]any{
		"cache_backend": safeCacheReadinessBackendLabel(info.Backend),
	}
	if cacheBackendIsRemote(info.Backend) {
		details["redis_url_configured"] = info.RedisURLSet
		details["tls_enabled"] = info.TLSEnabled
		if endpoint := safeCacheReadinessEndpoint(info.Endpoint, info.TLSEnabled); endpoint != "" {
			details["endpoint"] = endpoint
		}
		if info.Timeout > 0 {
			details["timeout"] = info.Timeout.String()
		}
	}
	if info.ConfigError != "" {
		// ConfigError is an exported field and injected CacheBackend
		// implementations are not trusted to redact URLs or credentials. Enforce
		// the public-readiness invariant at the serialization boundary.
		details["config_error"] = safeCacheReadinessConfigurationError(info)
	}
	return details
}

func safeCacheReadinessBackendLabel(backend string) string {
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case cacheBackendMemory:
		return cacheBackendMemory
	case cacheBackendRedis:
		return cacheBackendRedis
	case cacheBackendValkey:
		return cacheBackendValkey
	default:
		return "unknown"
	}
}

// safeCacheReadinessEndpoint accepts only the Redis wire schemes and rebuilds
// the locator from hostname and port. Userinfo, paths, queries, fragments, and
// malformed free-form values never cross the anonymous readiness boundary.
func safeCacheReadinessEndpoint(raw string, tlsEnabled bool) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return ""
	}
	switch strings.ToLower(parsed.Scheme) {
	case "redis", "rediss":
	default:
		return ""
	}
	host := strings.TrimSpace(parsed.Hostname())
	if host == "" {
		return ""
	}
	authority := host
	if port := parsed.Port(); port != "" {
		authority = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	scheme := "redis"
	if tlsEnabled {
		scheme = "rediss"
	}
	return scheme + "://" + authority
}

func safeCacheReadinessConfigurationError(info CacheBackendInfo) string {
	if cacheBackendIsRemote(info.Backend) {
		if !info.RedisURLSet {
			return "remote cache URL is not configured"
		}
		return "remote cache configuration is invalid"
	}
	return "cache backend configuration is invalid"
}

type memoryCacheEntry struct {
	payload   []byte
	expiresAt time.Time
}

type memoryRateBucket struct {
	count   int
	resetAt time.Time
}

type memoryFanoutSubscription struct {
	backend *memoryCacheBackend
	channel string
	ch      chan []byte
	once    sync.Once
}

type memoryCacheBackend struct {
	mu                sync.Mutex
	entries           map[string]memoryCacheEntry
	rateLimits        map[string]memoryRateBucket
	aiGlobalSlots     map[string]time.Time
	aiActorSlots      map[string]map[string]time.Time
	aiActorRateWindow map[string][]time.Time
	aiSlotSeq         atomic.Uint64
	subscribers       map[string]map[chan []byte]struct{}
	info              CacheBackendInfo
	writes            uint64
}

func newMemoryCacheBackend(cfg cacheRuntimeConfig) *memoryCacheBackend {
	return &memoryCacheBackend{
		entries:           make(map[string]memoryCacheEntry),
		rateLimits:        make(map[string]memoryRateBucket),
		aiGlobalSlots:     make(map[string]time.Time),
		aiActorSlots:      make(map[string]map[string]time.Time),
		aiActorRateWindow: make(map[string][]time.Time),
		subscribers:       make(map[string]map[chan []byte]struct{}),
		info: CacheBackendInfo{
			Backend:       cacheBackendMemory,
			KeyPrefix:     cfg.KeyPrefix,
			FanoutChannel: cfg.FanoutChannel,
		},
	}
}

func (m *memoryCacheBackend) Ping(context.Context) error {
	return nil
}

func (m *memoryCacheBackend) Info() CacheBackendInfo {
	return m.info
}

func (m *memoryCacheBackend) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for channel, subscribers := range m.subscribers {
		for ch := range subscribers {
			close(ch)
			delete(subscribers, ch)
		}
		delete(m.subscribers, channel)
	}
	return nil
}

func (m *memoryCacheBackend) SetRunSnapshot(ctx context.Context, snapshot RunLiveStateSnapshot, ttl time.Duration) error {
	if strings.TrimSpace(snapshot.TestID) == "" {
		return fmt.Errorf("run snapshot requires test id")
	}
	return m.setJSON(ctx, m.key("runs", snapshot.TestID, "snapshot"), snapshot, ttl)
}

func (m *memoryCacheBackend) GetRunSnapshot(ctx context.Context, testID string) (*RunLiveStateSnapshot, error) {
	var snapshot RunLiveStateSnapshot
	if err := m.getJSON(ctx, m.key("runs", testID, "snapshot"), &snapshot); err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func (m *memoryCacheBackend) SetGeneratorInventory(ctx context.Context, generators []GeneratorInventoryEntry, ttl time.Duration) error {
	return m.setJSON(ctx, m.key("generators", "inventory"), generators, ttl)
}

func (m *memoryCacheBackend) GetGeneratorInventory(ctx context.Context) ([]GeneratorInventoryEntry, error) {
	var generators []GeneratorInventoryEntry
	if err := m.getJSON(ctx, m.key("generators", "inventory"), &generators); err != nil {
		return nil, err
	}
	return generators, nil
}

func (m *memoryCacheBackend) SetSlotGeneratorInventory(ctx context.Context, slot int, generators []GeneratorInventoryEntry, ttl time.Duration) error {
	if slot <= 0 {
		return m.SetGeneratorInventory(ctx, generators, ttl)
	}
	return m.setJSON(ctx, m.key("generators", "inventory", fmt.Sprintf("slot:%d", slot)), generators, ttl)
}

func (m *memoryCacheBackend) GetSlotGeneratorInventory(ctx context.Context, slot int) ([]GeneratorInventoryEntry, error) {
	if slot <= 0 {
		return m.GetGeneratorInventory(ctx)
	}
	var generators []GeneratorInventoryEntry
	if err := m.getJSON(ctx, m.key("generators", "inventory", fmt.Sprintf("slot:%d", slot)), &generators); err != nil {
		return nil, err
	}
	return generators, nil
}

func (m *memoryCacheBackend) ReserveIdempotencyKey(ctx context.Context, key, ownerToken string, ttl time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if strings.TrimSpace(ownerToken) == "" {
		return false, errors.New("idempotency reservation requires an owner token")
	}
	key = m.key("idempotency", key)
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepExpiredOnWriteLocked(now)
	if entry, ok := m.entries[key]; ok && (entry.expiresAt.IsZero() || entry.expiresAt.After(now)) {
		return false, nil
	}
	m.entries[key] = memoryCacheEntry{payload: []byte(ownerToken), expiresAt: expiryForTTL(now, ttl)}
	return true, nil
}

func (m *memoryCacheBackend) ReleaseIdempotencyKey(ctx context.Context, key, ownerToken string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	key = m.key("idempotency", key)
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.entries[key]
	if !ok || string(entry.payload) != ownerToken {
		return false, nil
	}
	delete(m.entries, key)
	return true, nil
}

func (m *memoryCacheBackend) LoadOrStoreValue(ctx context.Context, key string, value []byte, ttl time.Duration) ([]byte, bool, error) {
	if err := validateLoadOrStoreValueInput(ctx, key, ttl); err != nil {
		return nil, false, err
	}
	cacheKey := m.key("atomic", key)
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepExpiredOnWriteLocked(now)
	if entry, ok := m.entries[cacheKey]; ok && (entry.expiresAt.IsZero() || entry.expiresAt.After(now)) {
		return append([]byte(nil), entry.payload...), true, nil
	}
	stored := append([]byte(nil), value...)
	m.entries[cacheKey] = memoryCacheEntry{payload: stored, expiresAt: expiryForTTL(now, ttl)}
	return append([]byte(nil), stored...), false, nil
}

func (m *memoryCacheBackend) AllowRateLimit(ctx context.Context, key string, limit int, window time.Duration) (bool, int, error) {
	if err := ctx.Err(); err != nil {
		return false, 0, err
	}
	if limit <= 0 {
		return true, 0, nil
	}
	if window <= 0 {
		window = time.Minute
	}
	cacheKey := m.key("rate-limit", key)
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepExpiredOnWriteLocked(now)
	bucket := m.rateLimits[cacheKey]
	if bucket.resetAt.IsZero() || !bucket.resetAt.After(now) {
		bucket = memoryRateBucket{resetAt: now.Add(window)}
	}
	bucket.count++
	m.rateLimits[cacheKey] = bucket
	remaining := limit - bucket.count
	if remaining < 0 {
		remaining = 0
	}
	return bucket.count <= limit, remaining, nil
}

func (m *memoryCacheBackend) SetCollectorSnapshot(ctx context.Context, collectorID string, payload []byte, ttl time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := strings.TrimSpace(collectorID)
	if id == "" {
		return errors.New("collector snapshot requires collector id")
	}
	if ttl <= 0 {
		ttl = collectorSnapshotRetention
	}
	key := m.key("collectors", id, "metrics")
	now := time.Now()
	stored := append([]byte(nil), payload...)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepExpiredOnWriteLocked(now)
	m.entries[key] = memoryCacheEntry{payload: stored, expiresAt: expiryForTTL(now, ttl)}
	return nil
}

func (m *memoryCacheBackend) GetCollectorSnapshot(ctx context.Context, collectorID string) ([]byte, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	id := strings.TrimSpace(collectorID)
	if id == "" {
		return nil, false, nil
	}
	key := m.key("collectors", id, "metrics")
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.entries[key]
	if !ok || (!entry.expiresAt.IsZero() && !entry.expiresAt.After(now)) {
		if ok {
			delete(m.entries, key)
		}
		return nil, false, nil
	}
	return append([]byte(nil), entry.payload...), true, nil
}

func (m *memoryCacheBackend) DeleteCollectorSnapshot(ctx context.Context, collectorID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := strings.TrimSpace(collectorID)
	if id == "" {
		return nil
	}
	key := m.key("collectors", id, "metrics")
	m.mu.Lock()
	delete(m.entries, key)
	m.mu.Unlock()
	return nil
}

func (m *memoryCacheBackend) AcquireAIAgentSlot(ctx context.Context, actorKey string, maxGlobal, maxActor, ratePerMin int, rateWindow, slotTTL time.Duration) (string, int, string, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, "", err
	}
	actorKey = strings.TrimSpace(actorKey)
	if actorKey == "" {
		actorKey = "anonymous"
	}
	if maxGlobal <= 0 {
		maxGlobal = aiAgentMaxConcurrentRequests
	}
	if maxActor <= 0 {
		maxActor = 1
	}
	if ratePerMin <= 0 {
		ratePerMin = aiAgentUserRateLimitCount
	}
	if rateWindow <= 0 {
		rateWindow = aiAgentUserRateLimitWindow
	}
	if slotTTL <= 0 {
		slotTTL = 2 * time.Minute
	}
	now := time.Now()
	cutoff := now.Add(-rateWindow)

	m.mu.Lock()
	defer m.mu.Unlock()
	for tok, exp := range m.aiGlobalSlots {
		if !exp.After(now) {
			delete(m.aiGlobalSlots, tok)
		}
	}
	actorSlots := m.aiActorSlots[actorKey]
	for tok, exp := range actorSlots {
		if !exp.After(now) {
			delete(actorSlots, tok)
		}
	}
	if len(actorSlots) >= maxActor {
		return "", http.StatusTooManyRequests, "an AI agent request is already in progress for your session", nil
	}
	if len(m.aiGlobalSlots) >= maxGlobal {
		return "", http.StatusTooManyRequests, "AI agent concurrency limit reached; retry shortly", nil
	}
	recent := m.aiActorRateWindow[actorKey]
	kept := recent[:0]
	for _, ts := range recent {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= ratePerMin {
		m.aiActorRateWindow[actorKey] = kept
		return "", http.StatusTooManyRequests, "AI agent request rate limit exceeded; retry in a minute", nil
	}
	token := fmt.Sprintf("ai-%d-%d", now.UnixNano(), m.aiSlotSeq.Add(1))
	exp := now.Add(slotTTL)
	m.aiActorRateWindow[actorKey] = append(kept, now)
	m.aiGlobalSlots[token] = exp
	if actorSlots == nil {
		actorSlots = make(map[string]time.Time)
		m.aiActorSlots[actorKey] = actorSlots
	}
	actorSlots[token] = exp
	return token, 0, "", nil
}

func (m *memoryCacheBackend) ReleaseAIAgentSlot(ctx context.Context, actorKey, leaseToken string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(leaseToken) == "" {
		return nil
	}
	actorKey = strings.TrimSpace(actorKey)
	if actorKey == "" {
		actorKey = "anonymous"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.aiGlobalSlots, leaseToken)
	if actorSlots := m.aiActorSlots[actorKey]; actorSlots != nil {
		delete(actorSlots, leaseToken)
		if len(actorSlots) == 0 {
			delete(m.aiActorSlots, actorKey)
		}
	}
	return nil
}

func (m *memoryCacheBackend) Publish(ctx context.Context, channel string, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	channel = m.key("fanout", cleanCacheKeyPart(channel))
	m.mu.Lock()
	subscribers := make([]chan []byte, 0, len(m.subscribers[channel]))
	for ch := range m.subscribers[channel] {
		subscribers = append(subscribers, ch)
	}
	m.mu.Unlock()
	for _, ch := range subscribers {
		msg := append([]byte(nil), payload...)
		select {
		case ch <- msg:
		default:
			slog.Warn("dropping memory fanout message for slow subscriber", "channel", channel)
		}
	}
	return nil
}

func (m *memoryCacheBackend) Subscribe(ctx context.Context, channel string) (FanoutSubscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	channel = m.key("fanout", cleanCacheKeyPart(channel))
	ch := make(chan []byte, 64)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.subscribers[channel] == nil {
		m.subscribers[channel] = make(map[chan []byte]struct{})
	}
	m.subscribers[channel][ch] = struct{}{}
	return &memoryFanoutSubscription{backend: m, channel: channel, ch: ch}, nil
}

func (m *memoryFanoutSubscription) Messages() <-chan []byte {
	return m.ch
}

func (m *memoryFanoutSubscription) Close() error {
	m.once.Do(func() {
		m.backend.mu.Lock()
		defer m.backend.mu.Unlock()
		if subscribers := m.backend.subscribers[m.channel]; subscribers != nil {
			if _, ok := subscribers[m.ch]; ok {
				delete(subscribers, m.ch)
				close(m.ch)
			}
			if len(subscribers) == 0 {
				delete(m.backend.subscribers, m.channel)
			}
		}
	})
	return nil
}

func (m *memoryCacheBackend) setJSON(ctx context.Context, key string, value any, ttl time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepExpiredOnWriteLocked(now)
	m.entries[key] = memoryCacheEntry{payload: payload, expiresAt: expiryForTTL(now, ttl)}
	return nil
}

func (m *memoryCacheBackend) sweepExpiredOnWriteLocked(now time.Time) {
	m.writes++
	if m.writes%256 != 0 {
		return
	}
	for key, entry := range m.entries {
		if !entry.expiresAt.IsZero() && !entry.expiresAt.After(now) {
			delete(m.entries, key)
		}
	}
	for key, bucket := range m.rateLimits {
		if !bucket.resetAt.IsZero() && !bucket.resetAt.After(now) {
			delete(m.rateLimits, key)
		}
	}
}

func (m *memoryCacheBackend) getJSON(ctx context.Context, key string, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now := time.Now()
	m.mu.Lock()
	entry, ok := m.entries[key]
	if !ok || (!entry.expiresAt.IsZero() && !entry.expiresAt.After(now)) {
		if ok {
			delete(m.entries, key)
		}
		m.mu.Unlock()
		return fs.ErrNotExist
	}
	payload := append([]byte(nil), entry.payload...)
	m.mu.Unlock()
	return json.Unmarshal(payload, out)
}

func (m *memoryCacheBackend) key(parts ...string) string {
	return joinCacheKey(m.info.KeyPrefix, parts...)
}

type redisFanoutSubscription struct {
	pubsub *redis.PubSub
	ch     chan []byte
	once   sync.Once
}

type redisCacheBackend struct {
	client *redis.Client
	info   CacheBackendInfo
}

func newRedisCacheBackend(cfg cacheRuntimeConfig) (*redisCacheBackend, error) {
	options, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		return nil, fmt.Errorf("parse APEXLOAD_REDIS_URL: %w", err)
	}
	if cfg.TLSEnabled && options.TLSConfig == nil {
		options.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if cfg.DialTimeout > 0 {
		options.DialTimeout = cfg.DialTimeout
	}
	if cfg.ReadTimeout > 0 {
		options.ReadTimeout = cfg.ReadTimeout
	}
	if cfg.WriteTimeout > 0 {
		options.WriteTimeout = cfg.WriteTimeout
	}
	// Cache callers use short per-operation deadlines. Without this option,
	// established connections can wait for the longer socket timeout instead.
	options.ContextTimeoutEnabled = true
	tlsEnabled := cfg.TLSEnabled || options.TLSConfig != nil
	label := cacheBackendRedis
	if strings.EqualFold(strings.TrimSpace(cfg.Backend), cacheBackendValkey) {
		label = cacheBackendValkey
	}
	return &redisCacheBackend{
		client: redis.NewClient(options),
		info: CacheBackendInfo{
			Backend:       label,
			KeyPrefix:     cfg.KeyPrefix,
			RedisURLSet:   true,
			TLSEnabled:    tlsEnabled,
			Timeout:       cfg.Timeout,
			FanoutChannel: cfg.FanoutChannel,
			Endpoint:      redactRedisEndpoint(options.Addr, tlsEnabled),
		},
	}, nil
}

// redactRedisEndpoint returns a credential-free scheme://host:port locator for a
// Redis/Valkey server. go-redis' parsed Addr is already just host:port (no
// username/password), so this never leaks secrets.
func redactRedisEndpoint(addr string, tlsEnabled bool) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	scheme := "redis"
	if tlsEnabled {
		scheme = "rediss"
	}
	return scheme + "://" + addr
}

func (r *redisCacheBackend) Ping(ctx context.Context) error {
	return r.client.Ping(ctx).Err()
}

func (r *redisCacheBackend) Info() CacheBackendInfo {
	return r.info
}

func (r *redisCacheBackend) Close() error {
	return r.client.Close()
}

func (r *redisCacheBackend) SetRunSnapshot(ctx context.Context, snapshot RunLiveStateSnapshot, ttl time.Duration) error {
	if strings.TrimSpace(snapshot.TestID) == "" {
		return fmt.Errorf("run snapshot requires test id")
	}
	return r.setJSON(ctx, r.key("runs", snapshot.TestID, "snapshot"), snapshot, ttl)
}

func (r *redisCacheBackend) GetRunSnapshot(ctx context.Context, testID string) (*RunLiveStateSnapshot, error) {
	var snapshot RunLiveStateSnapshot
	if err := r.getJSON(ctx, r.key("runs", testID, "snapshot"), &snapshot); err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func (r *redisCacheBackend) SetGeneratorInventory(ctx context.Context, generators []GeneratorInventoryEntry, ttl time.Duration) error {
	return r.setJSON(ctx, r.key("generators", "inventory"), generators, ttl)
}

func (r *redisCacheBackend) GetGeneratorInventory(ctx context.Context) ([]GeneratorInventoryEntry, error) {
	var generators []GeneratorInventoryEntry
	if err := r.getJSON(ctx, r.key("generators", "inventory"), &generators); err != nil {
		return nil, err
	}
	return generators, nil
}

func (r *redisCacheBackend) SetSlotGeneratorInventory(ctx context.Context, slot int, generators []GeneratorInventoryEntry, ttl time.Duration) error {
	if slot <= 0 {
		return r.SetGeneratorInventory(ctx, generators, ttl)
	}
	return r.setJSON(ctx, r.key("generators", "inventory", fmt.Sprintf("slot:%d", slot)), generators, ttl)
}

func (r *redisCacheBackend) GetSlotGeneratorInventory(ctx context.Context, slot int) ([]GeneratorInventoryEntry, error) {
	if slot <= 0 {
		return r.GetGeneratorInventory(ctx)
	}
	var generators []GeneratorInventoryEntry
	if err := r.getJSON(ctx, r.key("generators", "inventory", fmt.Sprintf("slot:%d", slot)), &generators); err != nil {
		return nil, err
	}
	return generators, nil
}

func (r *redisCacheBackend) ReserveIdempotencyKey(ctx context.Context, key, ownerToken string, ttl time.Duration) (bool, error) {
	if strings.TrimSpace(ownerToken) == "" {
		return false, errors.New("idempotency reservation requires an owner token")
	}
	if ttl <= 0 {
		ttl = time.Minute
	}
	return r.client.SetNX(ctx, r.key("idempotency", key), ownerToken, ttl).Result()
}

var redisReleaseIdempotencyScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)

func (r *redisCacheBackend) ReleaseIdempotencyKey(ctx context.Context, key, ownerToken string) (bool, error) {
	released, err := redisReleaseIdempotencyScript.Run(ctx, r.client, []string{r.key("idempotency", key)}, ownerToken).Int64()
	return released == 1, err
}

var redisLoadOrStoreValueScript = redis.NewScript(`
local existing = redis.call("GET", KEYS[1])
if existing then
  return {existing, 1}
end
redis.call("PSETEX", KEYS[1], ARGV[2], ARGV[1])
return {ARGV[1], 0}
`)

func (r *redisCacheBackend) LoadOrStoreValue(ctx context.Context, key string, value []byte, ttl time.Duration) ([]byte, bool, error) {
	if err := validateLoadOrStoreValueInput(ctx, key, ttl); err != nil {
		return nil, false, err
	}
	ttlMillis := ttl / time.Millisecond
	if ttl%time.Millisecond != 0 {
		ttlMillis++
	}
	values, err := redisLoadOrStoreValueScript.Run(ctx, r.client, []string{r.key("atomic", key)}, value, int64(ttlMillis)).Slice()
	if err != nil {
		return nil, false, err
	}
	if len(values) != 2 {
		return nil, false, fmt.Errorf("redis atomic load-or-store returned %d values, want 2", len(values))
	}
	actual, err := redisResultBytes(values[0])
	if err != nil {
		return nil, false, err
	}
	loaded, err := redisResultBool(values[1])
	if err != nil {
		return nil, false, err
	}
	return actual, loaded, nil
}

var redisRateLimitScript = redis.NewScript(`
local count = redis.call("INCR", KEYS[1])
local ttl = redis.call("PTTL", KEYS[1])
if ttl <= 0 then
  redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
return count
`)

func (r *redisCacheBackend) AllowRateLimit(ctx context.Context, key string, limit int, window time.Duration) (bool, int, error) {
	if limit <= 0 {
		return true, 0, nil
	}
	if window <= 0 {
		window = time.Minute
	}
	cacheKey := r.key("rate-limit", key)
	windowMillis := window / time.Millisecond
	if window%time.Millisecond != 0 {
		windowMillis++
	}
	count, err := redisRateLimitScript.Run(ctx, r.client, []string{cacheKey}, windowMillis).Int64()
	if err != nil {
		return false, 0, err
	}
	remaining := limit - int(count)
	if remaining < 0 {
		remaining = 0
	}
	return count <= int64(limit), remaining, nil
}

func (r *redisCacheBackend) SetCollectorSnapshot(ctx context.Context, collectorID string, payload []byte, ttl time.Duration) error {
	id := strings.TrimSpace(collectorID)
	if id == "" {
		return errors.New("collector snapshot requires collector id")
	}
	if ttl <= 0 {
		ttl = collectorSnapshotRetention
	}
	return r.client.Set(ctx, r.key("collectors", id, "metrics"), payload, ttl).Err()
}

func (r *redisCacheBackend) GetCollectorSnapshot(ctx context.Context, collectorID string) ([]byte, bool, error) {
	id := strings.TrimSpace(collectorID)
	if id == "" {
		return nil, false, nil
	}
	payload, err := r.client.Get(ctx, r.key("collectors", id, "metrics")).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return payload, true, nil
}

func (r *redisCacheBackend) DeleteCollectorSnapshot(ctx context.Context, collectorID string) error {
	id := strings.TrimSpace(collectorID)
	if id == "" {
		return nil
	}
	return r.client.Del(ctx, r.key("collectors", id, "metrics")).Err()
}

var redisAcquireAIAgentSlotScript = redis.NewScript(`
if redis and redis.replicate_commands then
  pcall(redis.replicate_commands)
end
local nowMs = tonumber(ARGV[1])
local okTime, t = pcall(redis.call, "TIME")
if okTime and type(t) == "table" and t[1] and t[2] then
  local sec = tonumber(t[1])
  local usec = tonumber(t[2])
  if sec and usec then
    nowMs = sec * 1000 + math.floor(usec / 1000)
  end
end
local maxGlobal = tonumber(ARGV[2])
local maxActor = tonumber(ARGV[3])
local rateLimit = tonumber(ARGV[4])
local slotTTLMs = tonumber(ARGV[5])
local rateWindowMs = tonumber(ARGV[6])
local token = ARGV[7]
local expireMs = nowMs + slotTTLMs
local rateCutoffMs = nowMs - rateWindowMs

redis.call("ZREMRANGEBYSCORE", KEYS[1], "-inf", nowMs)
redis.call("ZREMRANGEBYSCORE", KEYS[2], "-inf", nowMs)
if redis.call("ZCARD", KEYS[2]) >= maxActor then
  return {429, "an AI agent request is already in progress for your session"}
end
if redis.call("ZCARD", KEYS[1]) >= maxGlobal then
  return {429, "AI agent concurrency limit reached; retry shortly"}
end
redis.call("ZREMRANGEBYSCORE", KEYS[3], "-inf", rateCutoffMs)
if redis.call("ZCARD", KEYS[3]) >= rateLimit then
  return {429, "AI agent request rate limit exceeded; retry in a minute"}
end
local function ensureMinTTL(key, minTTLMs)
  local cur = tonumber(redis.call("PTTL", key)) or -1
  if cur < 0 or cur < minTTLMs then
    redis.call("PEXPIRE", key, minTTLMs)
  end
end

redis.call("ZADD", KEYS[1], expireMs, token)
ensureMinTTL(KEYS[1], slotTTLMs)
redis.call("ZADD", KEYS[2], expireMs, token)
ensureMinTTL(KEYS[2], slotTTLMs)
redis.call("ZADD", KEYS[3], nowMs, token)
ensureMinTTL(KEYS[3], rateWindowMs)
return {0, ""}
`)

var redisReleaseAIAgentSlotScript = redis.NewScript(`
redis.call("ZREM", KEYS[1], ARGV[1])
redis.call("ZREM", KEYS[2], ARGV[1])
return 1
`)

func (r *redisCacheBackend) AcquireAIAgentSlot(ctx context.Context, actorKey string, maxGlobal, maxActor, ratePerMin int, rateWindow, slotTTL time.Duration) (string, int, string, error) {
	actorKey = strings.TrimSpace(actorKey)
	if actorKey == "" {
		actorKey = "anonymous"
	}
	if maxGlobal <= 0 {
		maxGlobal = aiAgentMaxConcurrentRequests
	}
	if maxActor <= 0 {
		maxActor = 1
	}
	if ratePerMin <= 0 {
		ratePerMin = aiAgentUserRateLimitCount
	}
	if rateWindow <= 0 {
		rateWindow = aiAgentUserRateLimitWindow
	}
	if slotTTL <= 0 {
		slotTTL = 2 * time.Minute
	}
	nowMs := time.Now().UnixMilli()
	slotTTLMs := maxInt64(1, int64(slotTTL/time.Millisecond))
	rateWindowMs := maxInt64(1, int64(rateWindow/time.Millisecond))
	token := "ai-" + uuid.NewString()
	keys := []string{
		r.key("ai-agent", "{ai-agent}", "global-slots"),
		r.key("ai-agent", "{ai-agent}", "actor-slots", actorKey),
		r.key("ai-agent", "{ai-agent}", "actor-rate", actorKey),
	}
	res, err := redisAcquireAIAgentSlotScript.Run(ctx, r.client, keys, nowMs, maxGlobal, maxActor, ratePerMin, slotTTLMs, rateWindowMs, token).Slice()
	if err != nil {
		return "", 0, "", err
	}
	if len(res) != 2 {
		return "", 0, "", fmt.Errorf("redis AI agent slot acquire returned %d values, want 2", len(res))
	}
	statusCode, ok := res[0].(int64)
	if !ok {
		return "", 0, "", fmt.Errorf("redis AI agent slot acquire invalid status type %T", res[0])
	}
	if statusCode != 0 {
		reason, _ := res[1].(string)
		return "", int(statusCode), reason, nil
	}
	return token, 0, "", nil
}

func (r *redisCacheBackend) ReleaseAIAgentSlot(ctx context.Context, actorKey, leaseToken string) error {
	if strings.TrimSpace(leaseToken) == "" {
		return nil
	}
	actorKey = strings.TrimSpace(actorKey)
	if actorKey == "" {
		actorKey = "anonymous"
	}
	keys := []string{
		r.key("ai-agent", "{ai-agent}", "global-slots"),
		r.key("ai-agent", "{ai-agent}", "actor-slots", actorKey),
	}
	return redisReleaseAIAgentSlotScript.Run(ctx, r.client, keys, leaseToken).Err()
}

func (r *redisCacheBackend) Publish(ctx context.Context, channel string, payload []byte) error {
	return r.client.Publish(ctx, r.key("fanout", cleanCacheKeyPart(channel)), payload).Err()
}

func (r *redisCacheBackend) Subscribe(ctx context.Context, channel string) (FanoutSubscription, error) {
	pubsub := r.client.Subscribe(ctx, r.key("fanout", cleanCacheKeyPart(channel)))
	if _, err := pubsub.Receive(ctx); err != nil {
		_ = pubsub.Close()
		return nil, err
	}
	sub := &redisFanoutSubscription{
		pubsub: pubsub,
		ch:     make(chan []byte, 64),
	}
	go sub.run()
	return sub, nil
}

func (r *redisFanoutSubscription) run() {
	defer func() {
		_ = r.Close()
		close(r.ch)
	}()
	const (
		receiveInterval = 3 * time.Second
		pingTimeout     = 2 * time.Second
	)
	forward := func(msg *redis.Message) {
		if msg == nil {
			return
		}
		payload := []byte(msg.Payload)
		select {
		case r.ch <- payload:
		default:
			slog.Warn("dropping redis fanout message for slow subscriber", "channel", msg.Channel)
		}
	}
	for {
		msg, err := r.pubsub.ReceiveTimeout(context.Background(), receiveInterval)
		if err == nil {
			switch m := msg.(type) {
			case *redis.Message:
				forward(m)
			case *redis.Subscription, *redis.Pong:
			}
			continue
		}
		var netErr net.Error
		if !errors.As(err, &netErr) || !netErr.Timeout() {
			return
		}
		pingCtx, cancel := context.WithTimeout(context.Background(), pingTimeout)
		pingErr := r.pubsub.Ping(pingCtx)
		cancel()
		if pingErr != nil {
			return
		}
		deadline := time.Now().Add(pingTimeout)
		gotPong := false
		for !gotPong {
			rem := time.Until(deadline)
			if rem <= 0 {
				return
			}
			pmsg, perr := r.pubsub.ReceiveTimeout(context.Background(), rem)
			if perr != nil {
				return
			}
			switch m := pmsg.(type) {
			case *redis.Message:
				forward(m)
			case *redis.Pong:
				gotPong = true
			case *redis.Subscription:
			}
		}
	}
}

func (r *redisFanoutSubscription) Messages() <-chan []byte {
	return r.ch
}

func (r *redisFanoutSubscription) Close() error {
	var err error
	r.once.Do(func() {
		err = r.pubsub.Close()
	})
	return err
}

func (r *redisCacheBackend) setJSON(ctx context.Context, key string, value any, ttl time.Duration) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return r.client.Set(ctx, key, payload, ttl).Err()
}

func (r *redisCacheBackend) getJSON(ctx context.Context, key string, out any) error {
	payload, err := r.client.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return fs.ErrNotExist
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(payload, out)
}

func (r *redisCacheBackend) key(parts ...string) string {
	return joinCacheKey(r.info.KeyPrefix, parts...)
}

type unavailableCacheBackend struct {
	info CacheBackendInfo
	err  error
}

func (u *unavailableCacheBackend) Ping(context.Context) error {
	return u.err
}

func (u *unavailableCacheBackend) Info() CacheBackendInfo {
	return u.info
}

func (u *unavailableCacheBackend) Close() error {
	return nil
}

func (u *unavailableCacheBackend) SetRunSnapshot(context.Context, RunLiveStateSnapshot, time.Duration) error {
	return u.err
}

func (u *unavailableCacheBackend) GetRunSnapshot(context.Context, string) (*RunLiveStateSnapshot, error) {
	return nil, u.err
}

func (u *unavailableCacheBackend) SetGeneratorInventory(context.Context, []GeneratorInventoryEntry, time.Duration) error {
	return u.err
}

func (u *unavailableCacheBackend) GetGeneratorInventory(context.Context) ([]GeneratorInventoryEntry, error) {
	return nil, u.err
}

func (u *unavailableCacheBackend) ReserveIdempotencyKey(context.Context, string, string, time.Duration) (bool, error) {
	return false, u.err
}

func (u *unavailableCacheBackend) ReleaseIdempotencyKey(context.Context, string, string) (bool, error) {
	return false, u.err
}

func (u *unavailableCacheBackend) LoadOrStoreValue(context.Context, string, []byte, time.Duration) ([]byte, bool, error) {
	return nil, false, u.err
}

func (u *unavailableCacheBackend) AllowRateLimit(context.Context, string, int, time.Duration) (bool, int, error) {
	return false, 0, u.err
}

func (u *unavailableCacheBackend) Publish(context.Context, string, []byte) error {
	return u.err
}

func (u *unavailableCacheBackend) Subscribe(context.Context, string) (FanoutSubscription, error) {
	return nil, u.err
}

func (u *unavailableCacheBackend) SetCollectorSnapshot(context.Context, string, []byte, time.Duration) error {
	return u.err
}

func (u *unavailableCacheBackend) GetCollectorSnapshot(context.Context, string) ([]byte, bool, error) {
	return nil, false, u.err
}

func (u *unavailableCacheBackend) DeleteCollectorSnapshot(context.Context, string) error {
	return u.err
}

func (u *unavailableCacheBackend) AcquireAIAgentSlot(context.Context, string, int, int, int, time.Duration, time.Duration) (string, int, string, error) {
	return "", 0, "", u.err
}

func (u *unavailableCacheBackend) ReleaseAIAgentSlot(context.Context, string, string) error {
	return u.err
}

func expiryForTTL(now time.Time, ttl time.Duration) time.Time {
	if ttl <= 0 {
		return time.Time{}
	}
	return now.Add(ttl)
}

func validateLoadOrStoreValueInput(ctx context.Context, key string, ttl time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("atomic load-or-store requires a key")
	}
	if ttl <= 0 {
		return fmt.Errorf("atomic load-or-store requires a positive TTL")
	}
	return nil
}

func redisResultBytes(value any) ([]byte, error) {
	switch typed := value.(type) {
	case string:
		return []byte(typed), nil
	case []byte:
		return append([]byte(nil), typed...), nil
	default:
		return nil, fmt.Errorf("redis atomic load-or-store returned an invalid value type %T", value)
	}
}

func redisResultBool(value any) (bool, error) {
	switch typed := value.(type) {
	case int64:
		return typed != 0, nil
	case int:
		return typed != 0, nil
	case string:
		parsed, err := strconv.ParseInt(typed, 10, 64)
		if err != nil {
			return false, fmt.Errorf("parse redis atomic load-or-store flag: %w", err)
		}
		return parsed != 0, nil
	default:
		return false, fmt.Errorf("redis atomic load-or-store returned an invalid flag type %T", value)
	}
}

func joinCacheKey(prefix string, parts ...string) string {
	cleaned := []string{}
	if part := cleanCacheKeyPart(prefix); part != "" {
		cleaned = append(cleaned, part)
	}
	for _, part := range parts {
		part = cleanCacheKeyPart(part)
		if part != "" {
			cleaned = append(cleaned, part)
		}
	}
	return strings.Join(cleaned, ":")
}

// Readiness reasons for a Redis/Valkey that answers but refuses this
// controller: retrying does not heal either, so readiness stays not_ready.
const (
	cacheRefusedAuthentication = "authentication_failed"
	cacheRefusedTLS            = "tls_failed"
)

// cacheBackendRefusalReason classifies err as a refusal of this controller's
// credentials (NOAUTH, WRONGPASS, NOPERM, an old server's invalid-password
// reply) or of its TLS settings (an untrusted or mismatched certificate, a
// handshake alert, or a server that does not speak TLS). Anything else, such
// as a refused connection or a timeout, is an outage and returns "".
func cacheBackendRefusalReason(err error) string {
	if err == nil {
		return ""
	}
	// Only a server reply is judged by its text: the go-redis helpers fall
	// back to err.Error(), which is not safe to call on every error (an x509
	// error without its certificate panics) and could match a network error.
	var reply redis.Error
	if errors.As(err, &reply) {
		if redis.IsAuthError(reply) || redis.IsPermissionError(reply) {
			return cacheRefusedAuthentication
		}
		message := reply.Error()
		for _, prefix := range []string{"NOAUTH ", "WRONGPASS ", "NOPERM ", "ERR invalid password", "ERR invalid username-password", "ERR AUTH", "ERR Client sent AUTH"} {
			if strings.HasPrefix(message, prefix) {
				return cacheRefusedAuthentication
			}
		}
		return ""
	}
	var (
		verification *tls.CertificateVerificationError
		record       tls.RecordHeaderError
		alert        tls.AlertError
		unknownCA    x509.UnknownAuthorityError
		hostname     x509.HostnameError
		invalid      x509.CertificateInvalidError
	)
	if errors.As(err, &verification) || errors.As(err, &record) || errors.As(err, &alert) ||
		errors.As(err, &unknownCA) || errors.As(err, &hostname) || errors.As(err, &invalid) {
		return cacheRefusedTLS
	}
	// Over TCP, crypto/tls returns an alert the server sent (a client
	// certificate it requires, a version it refuses) as a net.OpError whose
	// Op is "remote error"; only crypto/tls uses that Op.
	var remote *net.OpError
	if errors.As(err, &remote) && remote.Op == "remote error" {
		return cacheRefusedTLS
	}
	return ""
}

// localRateLimitWarnInterval spaces the warnings that a route is metered by
// this controller alone while the shared cache is unreachable.
const localRateLimitWarnInterval = time.Minute

// allowSharedOrLocalRateLimit meters key in the shared cache and, while that
// cache is unreachable, in this controller's own memory (HA-09). It is for the
// limits that throttle churn rather than guard a secret, on routes an outage
// must not close: a reverse generator's reconnect and the login routes. The
// fallback budget is per controller, so across the fleet a caller gets at most
// the limit once per controller until the shared cache returns. A request whose
// own context has ended keeps the cache's error.
func (s *Server) allowSharedOrLocalRateLimit(ctx context.Context, limiter, key string, limit int, window time.Duration) (bool, int, error) {
	allowed, remaining, err := s.cache.AllowRateLimit(ctx, key, limit, window)
	if err == nil || ctx.Err() != nil {
		return allowed, remaining, err
	}
	return s.allowLocalRateLimit(ctx, limiter, key, limit, window, err)
}

// allowLocalRateLimit meters key in this controller's memory after the shared
// cache failed with cause. Each limiter warns at most once per
// localRateLimitWarnInterval, at DEBUG in between.
func (s *Server) allowLocalRateLimit(ctx context.Context, limiter, key string, limit int, window time.Duration, cause error) (bool, int, error) {
	s.localRateLimitsOnce.Do(func() {
		s.localRateLimits = newMemoryCacheBackend(cacheRuntimeConfig{})
	})
	logCacheUnavailable("rate_limit:"+limiter, "shared cache rate limit unavailable; metering on this controller until it returns", "limiter", limiter, "err", cause)
	return s.localRateLimits.AllowRateLimit(ctx, key, limit, window)
}

// cacheUnavailableWarnAt holds, per kind of shared-cache failure, when it was
// last logged at WARN (a *atomic.Int64 of Unix nanoseconds).
var cacheUnavailableWarnAt sync.Map

// logCacheUnavailable logs a shared-cache failure of kind at WARN at most once
// per localRateLimitWarnInterval, and at DEBUG in between, so an outage does
// not write a WARN line per request.
func logCacheUnavailable(kind, message string, args ...any) {
	logCacheUnavailableAt(slog.Default(), time.Now(), kind, message, args...)
}

func logCacheUnavailableAt(logger *slog.Logger, at time.Time, kind, message string, args ...any) {
	value, ok := cacheUnavailableWarnAt.Load(kind)
	if !ok {
		value, _ = cacheUnavailableWarnAt.LoadOrStore(kind, new(atomic.Int64))
	}
	warnAt := value.(*atomic.Int64)
	now := at.UnixNano()
	if last := warnAt.Load(); (last == 0 || now-last >= int64(localRateLimitWarnInterval)) && warnAt.CompareAndSwap(last, now) {
		logger.Warn(message, args...)
		return
	}
	logger.Debug(message, args...)
}
