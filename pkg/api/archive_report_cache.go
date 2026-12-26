package api

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	runArchiveReportCacheEntries   = 16
	runArchiveManifestCacheEntries = 128
	runArchiveReportCacheBytes     = int64(128 << 20)
	runArchiveManifestCacheBytes   = int64(64 << 20)
)

type boundedArchiveCacheEntry[T any] struct {
	key   string
	value *T
	size  int64
}

type boundedArchiveCacheCall[T any] struct {
	done  chan struct{}
	value *T
	err   error
	cache bool
	size  int64
	// waiters and cancel are used only by getOrLoadShared: the callers still
	// waiting, and the load's cancel func for when the last one leaves.
	waiters int
	cancel  context.CancelFunc
}

// boundedArchiveCache is a small LRU with per-key singleflight. Reports can be
// sizable, so an unbounded process-global map leaks memory as archives are
// viewed over the lifetime of a controller.
type boundedArchiveCache[T any] struct {
	mu       sync.Mutex
	max      int
	maxBytes int64
	bytes    int64
	weigh    func(*T) int64
	items    map[string]*list.Element
	lru      list.List
	inFlight map[string]*boundedArchiveCacheCall[T]
}

func newBoundedArchiveCache[T any](max int) *boundedArchiveCache[T] {
	return newWeightedBoundedArchiveCache[T](max, 0, nil)
}

func newWeightedBoundedArchiveCache[T any](max int, maxBytes int64, weigh func(*T) int64) *boundedArchiveCache[T] {
	if max < 1 {
		max = 1
	}
	return &boundedArchiveCache[T]{
		max:      max,
		maxBytes: maxBytes,
		weigh:    weigh,
		items:    make(map[string]*list.Element),
		inFlight: make(map[string]*boundedArchiveCacheCall[T]),
	}
}

func (c *boundedArchiveCache[T]) getOrLoad(key string, load func() (*T, error)) (*T, error) {
	return c.getOrLoadContext(context.Background(), key, load)
}

// getOrLoadContext lets each waiter abandon an in-flight load independently.
// The load itself is owned by the cache call, not by whichever HTTP request won
// the singleflight race, so one canceled client cannot poison healthy waiters.
func (c *boundedArchiveCache[T]) getOrLoadContext(ctx context.Context, key string, load func() (*T, error)) (*T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if key == "" {
		return load()
	}
	c.mu.Lock()
	if element := c.items[key]; element != nil {
		c.lru.MoveToFront(element)
		value := element.Value.(*boundedArchiveCacheEntry[T]).value
		c.mu.Unlock()
		return value, nil
	}
	if call := c.inFlight[key]; call != nil {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.value, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &boundedArchiveCacheCall[T]{done: make(chan struct{}), cache: true}
	c.inFlight[key] = call
	c.mu.Unlock()
	go c.completeLoad(key, call, load)
	select {
	case <-call.done:
		return call.value, call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// peek returns the cached value for key without loading it, or nil. It
// neither waits for an in-flight load nor changes the LRU order.
func (c *boundedArchiveCache[T]) peek(key string) *T {
	if key == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if element := c.items[key]; element != nil {
		return element.Value.(*boundedArchiveCacheEntry[T]).value
	}
	return nil
}

// getOrLoadShared is getOrLoadContext for a load nobody else needs once its
// callers are gone: the load runs under its own context, which no single
// caller can cancel, and it is canceled when the last waiting caller leaves.
// A caller arriving after that starts a fresh load.
func (c *boundedArchiveCache[T]) getOrLoadShared(ctx context.Context, key string, load func(context.Context) (*T, error)) (*T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if key == "" {
		return load(ctx)
	}
	c.mu.Lock()
	if element := c.items[key]; element != nil {
		c.lru.MoveToFront(element)
		value := element.Value.(*boundedArchiveCacheEntry[T]).value
		c.mu.Unlock()
		return value, nil
	}
	call := c.inFlight[key]
	if call == nil {
		loadCtx, cancel := context.WithCancel(context.Background())
		call = &boundedArchiveCacheCall[T]{done: make(chan struct{}), cache: true, cancel: cancel}
		c.inFlight[key] = call
		go c.completeLoad(key, call, func() (*T, error) {
			defer cancel()
			return load(loadCtx)
		})
	}
	call.waiters++
	c.mu.Unlock()
	select {
	case <-call.done:
		return call.value, call.err
	case <-ctx.Done():
	}
	c.mu.Lock()
	call.waiters--
	select {
	case <-call.done:
		// Completed meanwhile (done is closed under c.mu).
	default:
		if call.waiters == 0 && call.cancel != nil {
			call.cancel()
			if c.inFlight[key] == call {
				delete(c.inFlight, key)
			}
		}
	}
	c.mu.Unlock()
	return nil, ctx.Err()
}

func (c *boundedArchiveCache[T]) completeLoad(key string, call *boundedArchiveCacheCall[T], load func() (*T, error)) {
	loadedSize := int64(0)
	cacheEligible := true
	// The cache owns this goroutine, so it also owns its panic boundary. Without
	// recovery here, a loader panic escapes net/http's per-request recovery and
	// terminates the controller process. Convert it into a disclosure-safe error,
	// complete every waiter, and leave the key retryable.
	func() {
		defer func() {
			if recover() != nil {
				call.value = nil
				// The same archive panics the same loader again: permanent.
				call.err = markRunArchiveUnreadable(errors.New("archive cache load failed"))
				cacheEligible = false
			}
		}()
		call.value, call.err = load()
		if call.err == nil && call.value != nil && c.weigh != nil {
			loadedSize = c.weigh(call.value)
			if loadedSize < 0 || (c.maxBytes > 0 && loadedSize > c.maxBytes) {
				cacheEligible = false
			}
		}
	}()

	c.mu.Lock()
	// Invalidation can detach this call and install a newer load under the same
	// key. Only remove the registry entry when it still belongs to this exact
	// call; an older completion must not erase the replacement singleflight.
	if c.inFlight[key] == call {
		delete(c.inFlight, key)
	}
	call.size = loadedSize
	call.cache = call.cache && cacheEligible
	if call.cache && call.err == nil && call.value != nil {
		element := c.lru.PushFront(&boundedArchiveCacheEntry[T]{key: key, value: call.value, size: call.size})
		c.items[key] = element
		c.bytes += call.size
		for c.lru.Len() > c.max || (c.maxBytes > 0 && c.bytes > c.maxBytes) {
			oldest := c.lru.Back()
			entry := oldest.Value.(*boundedArchiveCacheEntry[T])
			delete(c.items, entry.key)
			c.bytes -= entry.size
			c.lru.Remove(oldest)
		}
	}
	close(call.done)
	c.mu.Unlock()
}

func (c *boundedArchiveCache[T]) deleteTest(testID string) {
	prefix := strings.TrimSpace(testID) + "|"
	if prefix == "|" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, element := range c.items {
		if strings.HasPrefix(key, prefix) {
			c.bytes -= element.Value.(*boundedArchiveCacheEntry[T]).size
			delete(c.items, key)
			c.lru.Remove(element)
		}
	}
	for key, call := range c.inFlight {
		if strings.HasPrefix(key, prefix) {
			call.cache = false
			// Existing waiters may finish against their pre-invalidation snapshot,
			// but requests that arrive after invalidation must start a fresh load.
			delete(c.inFlight, key)
		}
	}
}

func (c *boundedArchiveCache[T]) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lru.Len()
}

type archiveJSONCountingWriter struct {
	bytes int64
}

func (w *archiveJSONCountingWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > int64(^uint64(0)>>1)-w.bytes {
		return 0, io.ErrShortWrite
	}
	w.bytes += int64(len(data))
	return len(data), nil
}

func archiveJSONWeight[T any](value *T) int64 {
	if value == nil {
		return 0
	}
	writer := &archiveJSONCountingWriter{}
	if err := json.NewEncoder(writer).Encode(value); err != nil {
		return -1
	}
	return writer.bytes
}

// boundedCache is the small untyped LRU shared by lightweight process caches
// whose callers need explicit Load, Store, and Delete operations.
type boundedCache struct {
	mu      sync.Mutex
	max     int
	entries map[string]*list.Element
	order   *list.List // front = most recently used
}

type boundedCacheEntry struct {
	key   string
	value any
}

func newBoundedCache(max int) *boundedCache {
	return &boundedCache{max: max, entries: make(map[string]*list.Element), order: list.New()}
}

func (c *boundedCache) Load(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(element)
	return element.Value.(*boundedCacheEntry).value, true
}

func (c *boundedCache) Delete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if element, ok := c.entries[key]; ok {
		c.order.Remove(element)
		delete(c.entries, key)
	}
}

func (c *boundedCache) Store(key string, value any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if element, ok := c.entries[key]; ok {
		element.Value.(*boundedCacheEntry).value = value
		c.order.MoveToFront(element)
		return
	}
	c.entries[key] = c.order.PushFront(&boundedCacheEntry{key: key, value: value})
	for c.max > 0 && c.order.Len() > c.max {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		c.order.Remove(oldest)
		delete(c.entries, oldest.Value.(*boundedCacheEntry).key)
	}
}

func (c *archiveReadCaches) cachedRunArchiveReport(record *storage.RunArchiveRecord) (*RunArchiveReport, error) {
	key := runArchiveReportCacheKey(record)
	report, err := c.reports.getOrLoad(key, func() (*RunArchiveReport, error) {
		return buildRunArchiveReport(record)
	})
	if err != nil {
		return nil, err
	}
	return cloneRunArchiveReport(report)
}

// runArchiveReportComputationRevision names what buildRunArchiveReport
// computes; it ends the report cache key, so a controller never serves a
// report cached before a change to the computed fields. Bump it with every
// such change (EX5: server KPIs, breach windows and SLA status keys; MP4.2:
// device_sessions_unopened; MP7.1: device_experience, and again for its
// chart points' ui_max_ms and their millisecond stretches; MP7.2: the
// timing rows' launch; MP1.3: device_selector and availability_notes; IOS1:
// the timing rows' ready_before_tap and the section's timing_notes, and again
// for response times over the timed rows only and the not_timed SLA status, and
// again for no response time at all where no row was timed; IOS2: the device
// rows' not_responding_unavailable and crash reasons, and launches not counted;
// IOS3: the device rows' device_kind, window_size, orientation and thermal
// states, and the section's device_notes, and again for the findings on them and
// the wording of the notes; IOS5: why a timing row's runs were not timed, and
// again for the device rows' video_recording, and again for the plain reasons
// of device rows in the error patterns).
const runArchiveReportComputationRevision = "report-compute.ios10"

func runArchiveReportCacheKey(record *storage.RunArchiveRecord) string {
	if record == nil {
		return ""
	}
	// The test id leads: deleteTest drops a run's entries by that prefix.
	parts := []string{
		strings.TrimSpace(record.TestID),
		strings.TrimSpace(record.ManifestPath),
		strings.TrimSpace(record.ManifestSHA256),
		strconv.FormatInt(record.CompletedAt.UnixNano(), 10),
		strconv.FormatInt(record.TransactionCount, 10),
		strconv.FormatInt(record.ResourceSampleCount, 10),
		strconv.FormatInt(record.IntervalSummaryCount, 10),
		runArchiveReportComputationRevision,
	}
	return strings.Join(parts, "|")
}

func cloneRunArchiveReport(report *RunArchiveReport) (*RunArchiveReport, error) {
	if report == nil {
		return nil, nil
	}
	// The report alone decides whether it round-trips.
	data, err := json.Marshal(report)
	if err != nil {
		return nil, markRunArchiveUnreadable(err)
	}
	var cloned RunArchiveReport
	if err := json.Unmarshal(data, &cloned); err != nil {
		return nil, markRunArchiveUnreadable(err)
	}
	return &cloned, nil
}

func (c *archiveReadCaches) cachedRunArchiveManifest(record *storage.RunArchiveRecord) (*RunArchiveManifest, error) {
	lease, err := acquireArchiveMaterialized(context.Background(), record)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	key := runArchiveReportCacheKey(record)
	manifest, err := c.manifests.getOrLoad(key, func() (*RunArchiveManifest, error) {
		return loadRunArchiveManifestFromRecord(record)
	})
	if err != nil {
		return nil, err
	}
	return cloneRunArchiveManifest(manifest)
}

func cloneRunArchiveManifest(manifest *RunArchiveManifest) (*RunArchiveManifest, error) {
	if manifest == nil {
		return nil, nil
	}
	// The manifest alone decides whether it round-trips.
	data, err := json.Marshal(manifest)
	if err != nil {
		return nil, markRunArchiveUnreadable(err)
	}
	var cloned RunArchiveManifest
	if err := json.Unmarshal(data, &cloned); err != nil {
		return nil, markRunArchiveUnreadable(err)
	}
	return &cloned, nil
}

func (c *archiveReadCaches) forgetRunArchiveCache(testID string) {
	c.catalogIdentities.deleteTest(testID)
	c.reports.deleteTest(testID)
	c.manifests.deleteTest(testID)
	c.sanitizedPlans.deleteTest(testID)
	c.waterfalls.deleteTest(testID)
	c.iterationWaterfalls.deleteTest(testID)
	c.deviceSteps.deleteTest(testID)
	c.deviceLogCatalogs.deleteTest(testID)
	c.deviceLogIndexes.deleteTest(testID)
}
