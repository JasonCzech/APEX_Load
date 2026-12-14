package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	maxHubClients             = 1024
	maxHubFanoutPublishes     = 32
	websocketClientSendBuffer = 64
	maxHubTrackedTestDrops    = 4096
)

type hubTestDropCounters struct {
	droppedBroadcasts atomic.Int64
	droppedClientMsgs atomic.Int64
}

type Hub struct {
	clients                map[*Client]bool
	clientsMu              sync.RWMutex
	broadcast              chan hubBroadcast
	register               chan *Client
	unregister             chan *Client
	done                   chan struct{}
	stopOnce               sync.Once
	clientSlots            chan struct{}
	droppedBroadcasts      atomic.Int64
	droppedClientMsgs      atomic.Int64
	rejectedClients        atomic.Int64
	testDropsMu            sync.RWMutex
	testDrops              map[string]*hubTestDropCounters
	fanoutMu               sync.RWMutex
	fanout                 FanoutBus
	fanoutChannel          string
	fanoutOrigin           string
	fanoutCtx              context.Context
	fanoutCancel           context.CancelFunc
	fanoutLifecycleMu      sync.Mutex
	fanoutStopping         bool
	fanoutRemoteConfigured bool
	fanoutActive           bool
	fanoutWG               sync.WaitGroup
	fanoutSlots            chan struct{}
	droppedFanout          atomic.Int64
	// failedFanout counts publishes the bus refused; consecutiveFanoutFailures
	// resets on the next successful publish. Both feed the health signal so
	// an owner whose events no longer reach the other controllers is visible
	// (SO-17).
	failedFanout              atomic.Int64
	consecutiveFanoutFailures atomic.Int64
	allowedOriginsMu          sync.RWMutex
	allowedOrigins            []string
	originAuthProvider        func(context.Context) AuthSettings
}

func (h *Hub) SetOriginAuthProvider(provider func(context.Context) AuthSettings) {
	if h == nil {
		return
	}
	h.allowedOriginsMu.Lock()
	defer h.allowedOriginsMu.Unlock()
	h.originAuthProvider = provider
}

// SetAllowedOrigins configures the Origin allow-list enforced during the
// WebSocket upgrade. It shares originAllowed with the CORS middleware so the
// two policies cannot drift.
func (h *Hub) SetAllowedOrigins(origins []string) {
	if h == nil {
		return
	}
	h.allowedOriginsMu.Lock()
	defer h.allowedOriginsMu.Unlock()
	h.allowedOrigins = append([]string(nil), origins...)
}

func (h *Hub) upgrader() websocket.Upgrader {
	return websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 4096,
		CheckOrigin: func(r *http.Request) bool {
			h.allowedOriginsMu.RLock()
			allowedOrigins := append([]string(nil), h.allowedOrigins...)
			authProvider := h.originAuthProvider
			h.allowedOriginsMu.RUnlock()
			var auth *AuthSettings
			if authProvider != nil && strings.TrimSpace(r.Header.Get("Origin")) != "" {
				settings := authProvider(r.Context())
				auth = &settings
			}
			decision := evaluateOriginPolicyWithAuth(allowedOrigins, r, auth)
			// As with HTTP CORS, a wildcard must not authorize ambient browser
			// credentials. Otherwise any site could open a cross-origin WebSocket
			// carrying the user's session cookie.
			return decision.allowed && !(decision.wildcard && strings.TrimSpace(r.Header.Get("Cookie")) != "")
		},
	}
}

type HubStats struct {
	ConnectedClients       int   `json:"connected_clients"`
	DroppedBroadcasts      int64 `json:"dropped_broadcasts,omitempty"`
	DroppedClientMessages  int64 `json:"dropped_client_messages,omitempty"`
	RejectedClients        int64 `json:"rejected_clients,omitempty"`
	DroppedFanoutPublishes int64 `json:"dropped_fanout_publishes,omitempty"`
	FailedFanoutPublishes  int64 `json:"failed_fanout_publishes,omitempty"`
	FanoutPublishFailing   bool  `json:"fanout_publish_failing,omitempty"`
}

// fanoutPublishFailureThreshold is how many publishes in a row must fail
// before the hub reports its fan-out publishing as failing; one transient
// error does not flip the health signal.
const fanoutPublishFailureThreshold = 3

// FanoutPublishFailing reports whether this controller's recent fan-out
// publishes are failing, so its events are not reaching other controllers.
func (h *Hub) FanoutPublishFailing() bool {
	return h != nil && h.consecutiveFanoutFailures.Load() >= fanoutPublishFailureThreshold
}

type Client struct {
	hub            *Hub
	conn           *websocket.Conn
	send           chan hubBroadcast
	testID         string // empty = all tests, set = specific test
	debugSessionID string // empty = shared/test stream, set = single debug session stream
	projectID      string // empty = all projects, set = specific project
	// testProjectID is the project a test stream was authorized for. An event
	// that names another project is a different run reusing the ID.
	testProjectID           string
	fanoutBacked            bool
	fanoutNeeded            func() bool
	registered              chan bool
	authorized              func() bool
	authorizedDetailed      func() (bool, bool)
	debugAuthorized         func(context.Context, string) bool
	debugAuthorizedDetailed func(context.Context, string) (bool, bool)
	deliveryAuth            func(context.Context) bool
	deliveryAuthDetailed    func(context.Context) (bool, bool)
	authContext             context.Context
	authCancel              context.CancelFunc
	slotHeld                bool
	slotOnce                sync.Once
	transientAuthMissCount  int
	firstTransientAuthAt    time.Time
}

type websocketFanoutEnvelope struct {
	Origin       string          `json:"origin"`
	SentAt       time.Time       `json:"sent_at"`
	TestID       string          `json:"test_id,omitempty"`
	ProjectID    string          `json:"project_id,omitempty"`
	BroadcastAll bool            `json:"broadcast_all,omitempty"`
	Payload      json.RawMessage `json:"payload"`
}

type hubBroadcast struct {
	payload        []byte
	testID         string
	projectID      string
	broadcastAll   bool
	debug          bool
	debugProject   string
	debugSessionID string
}

func NewHub() *Hub {
	return newHubWithLimits(maxHubClients, maxHubFanoutPublishes)
}

func newHubWithLimits(maxClients int, maxFanoutPublishes int) *Hub {
	if maxClients <= 0 {
		maxClients = maxHubClients
	}
	if maxFanoutPublishes <= 0 {
		maxFanoutPublishes = maxHubFanoutPublishes
	}
	fanoutCtx, fanoutCancel := context.WithCancel(context.Background())
	return &Hub{
		clients:      make(map[*Client]bool),
		broadcast:    make(chan hubBroadcast, 256),
		register:     make(chan *Client),
		unregister:   make(chan *Client),
		done:         make(chan struct{}),
		clientSlots:  make(chan struct{}, maxClients),
		testDrops:    make(map[string]*hubTestDropCounters),
		fanoutCtx:    fanoutCtx,
		fanoutCancel: fanoutCancel,
		fanoutSlots:  make(chan struct{}, maxFanoutPublishes),
	}
}

func (h *Hub) SetFanout(bus FanoutBus, origin string, channel string) {
	if h == nil {
		return
	}
	h.fanoutMu.Lock()
	defer h.fanoutMu.Unlock()
	h.fanout = bus
	h.fanoutOrigin = origin
	h.fanoutChannel = channel
}

func (h *Hub) ConfigureRemoteFanout(enabled bool) {
	if h == nil {
		return
	}
	h.clientsMu.Lock()
	h.fanoutRemoteConfigured = enabled
	if !enabled {
		h.fanoutActive = false
	}
	h.clientsMu.Unlock()
}

func (h *Hub) SetFanoutActive(active bool) {
	if h == nil {
		return
	}
	h.clientsMu.Lock()
	h.fanoutActive = active
	h.clientsMu.Unlock()
	if !active {
		h.CloseFanoutBackedClients()
	}
}

var wsCloseAsyncSem = make(chan struct{}, 32)

func closeWebSocketConnAsync(conn *websocket.Conn, reason string) {
	if conn == nil {
		return
	}
	select {
	case wsCloseAsyncSem <- struct{}{}:
		go func() {
			defer func() { <-wsCloseAsyncSem }()
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseServiceRestart, reason), time.Now().Add(time.Second))
			_ = conn.Close()
		}()
	default:
		_ = conn.Close()
	}
}

func (h *Hub) Run() {
	for {
		select {
		case <-h.done:
			h.clientsMu.Lock()
			for c := range h.clients {
				close(c.send)
				delete(h.clients, c)
				c.releaseSlot()
			}
			h.clientsMu.Unlock()
			return

		case client := <-h.register:
			h.clientsMu.Lock()
			if client.fanoutBacked && h.fanoutRemoteConfigured && !h.fanoutActive {
				h.clientsMu.Unlock()
				if client.authCancel != nil {
					client.authCancel()
				}
				closeWebSocketConnAsync(client.conn, "live fanout disconnected; reconnect")
				close(client.send)
				client.releaseSlot()
				if client.registered != nil {
					select {
					case client.registered <- false:
					default:
					}
				}
				slog.Info("rejected fanout-backed websocket client during fanout disconnect", "test_filter", client.testID, "project_filter", client.projectID)
				continue
			}
			h.clients[client] = true
			reconcileFanout := h.fanoutRemoteConfigured && !h.fanoutActive && client.fanoutNeeded != nil
			clientCount := len(h.clients)
			h.clientsMu.Unlock()
			if client.registered != nil {
				select {
				case client.registered <- true:
				default:
				}
			}
			if reconcileFanout {
				go h.ReconcileFanoutBackedClients()
			}
			slog.Info("websocket client connected", "test_filter", client.testID, "project_filter", client.projectID, "clients", clientCount)

		case client := <-h.unregister:
			h.clientsMu.Lock()
			if _, ok := h.clients[client]; ok {
				close(client.send)
				delete(h.clients, client)
				client.releaseSlot()
			}
			clientCount := len(h.clients)
			h.clientsMu.Unlock()
			slog.Info("websocket client disconnected", "clients", clientCount)

		case msg := <-h.broadcast:
			h.clientsMu.RLock()
			for client := range h.clients {
				if client.debugSessionID != "" {
					if !msg.debug || msg.debugSessionID != client.debugSessionID {
						continue
					}
				} else if !msg.broadcastAll {
					if client.testID != "" && msg.testID != client.testID {
						continue
					}
					if client.projectID != "" && msg.projectID != client.projectID {
						continue
					}
					if client.testProjectID != "" && msg.projectID != "" && msg.projectID != client.testProjectID {
						continue
					}
				}
				select {
				case client.send <- msg:
				default:
					h.droppedClientMsgs.Add(1)
					h.recordTestClientDrop(msg.testID)
					// slow client — drop message
				}
			}
			h.clientsMu.RUnlock()
		}
	}
}

func (h *Hub) Stop() {
	if h == nil {
		return
	}
	h.stopOnce.Do(func() {
		h.fanoutLifecycleMu.Lock()
		h.fanoutStopping = true
		if h.fanoutCancel != nil {
			h.fanoutCancel()
		}
		h.fanoutLifecycleMu.Unlock()
		close(h.done)
		h.fanoutWG.Wait()
	})
}

func (c *Client) isFanoutBacked() bool {
	return c != nil && (c.fanoutBacked || (c.fanoutNeeded != nil && c.fanoutNeeded()))
}

// ReconcileFanoutBackedClients disconnects active fanout-dependent clients
// whenever remote fanout is configured and currently disconnected, covering
// slot transitions and registration/disconnect races without running dynamic
// callbacks inside Hub.Run().
func (h *Hub) ReconcileFanoutBackedClients() int {
	if h == nil {
		return 0
	}
	h.clientsMu.RLock()
	shouldClose := h.fanoutRemoteConfigured && !h.fanoutActive && len(h.clients) > 0
	h.clientsMu.RUnlock()
	if !shouldClose {
		return 0
	}
	return h.CloseFanoutBackedClients()
}

// CloseFanoutBackedClients closes WebSocket connections served via remote
// fanout (non-owner direct fanout streams) when live fanout subscription drops
// so clients immediately reconnect and route to the owner controller.
func (h *Hub) CloseFanoutBackedClients() int {
	if h == nil {
		return 0
	}
	h.clientsMu.RLock()
	clients := make([]*Client, 0, len(h.clients))
	for c := range h.clients {
		if c != nil {
			clients = append(clients, c)
		}
	}
	h.clientsMu.RUnlock()
	targets := make([]*Client, 0)
	for _, c := range clients {
		if c.isFanoutBacked() {
			targets = append(targets, c)
		}
	}
	for _, c := range targets {
		c.authCancel()
		closeWebSocketConnAsync(c.conn, "live fanout disconnected; reconnect")
	}
	return len(targets)
}

// fanoutResyncPayload tells a live-update client that events relayed from
// other controllers may have been lost and its views should be refetched.
var fanoutResyncPayload = []byte(`{"type":"resync","reason":"fanout_gap","broadcast_all":true}`)

// NotifyFanoutResync queues the resync message for this controller's
// live-update clients (debugger streams excluded) after a fan-out gap. It is
// delivered locally only, never published to other controllers. It reports
// false when the broadcast queue is full, so the caller retries; a stopped hub
// has no clients and reports true.
func (h *Hub) NotifyFanoutResync() bool {
	if h == nil {
		return true
	}
	msg := newHubBroadcast(fanoutResyncPayload)
	select {
	case <-h.done:
		return true
	case h.broadcast <- msg:
		return true
	default:
		return false
	}
}

func (h *Hub) Broadcast(msg []byte) {
	// A caller may reuse or mutate its buffer after Broadcast returns. Preserve
	// the classified payload so authorization always covers the bytes delivered.
	broadcast := newHubBroadcast(append([]byte(nil), msg...))
	h.broadcastLocal(broadcast)
	h.publishFanout(broadcast)
}

func (h *Hub) broadcastLocal(msg hubBroadcast) {
	select {
	case <-h.done:
		h.droppedBroadcasts.Add(1)
		h.recordTestBroadcastDrop(msg.testID)
		return
	default:
	}
	select {
	case h.broadcast <- msg:
	case <-h.done:
		h.droppedBroadcasts.Add(1)
		h.recordTestBroadcastDrop(msg.testID)
	default:
		h.droppedBroadcasts.Add(1)
		h.recordTestBroadcastDrop(msg.testID)
	}
}

func (h *Hub) publishFanout(msg hubBroadcast) {
	// Debugger sessions and their raw evidence are owned by one controller.
	// Never put credentials on a shared pub/sub bus, including during rolling
	// upgrades when an older subscriber would not enforce editor access.
	if msg.debug {
		return
	}
	h.fanoutMu.RLock()
	bus := h.fanout
	channel := h.fanoutChannel
	origin := h.fanoutOrigin
	h.fanoutMu.RUnlock()
	if bus == nil || channel == "" || origin == "" || len(msg.payload) == 0 {
		return
	}
	payload, err := json.Marshal(websocketFanoutEnvelope{
		Origin:       origin,
		SentAt:       time.Now().UTC(),
		TestID:       msg.testID,
		ProjectID:    msg.projectID,
		BroadcastAll: msg.broadcastAll,
		Payload:      append([]byte(nil), msg.payload...),
	})
	if err != nil {
		slog.Warn("failed to marshal websocket fanout envelope", "err", err)
		return
	}
	h.fanoutLifecycleMu.Lock()
	if h.fanoutStopping {
		h.fanoutLifecycleMu.Unlock()
		h.droppedFanout.Add(1)
		return
	}
	select {
	case h.fanoutSlots <- struct{}{}:
	default:
		h.fanoutLifecycleMu.Unlock()
		h.droppedFanout.Add(1)
		return
	}
	h.fanoutWG.Add(1)
	parentCtx := h.fanoutCtx
	h.fanoutLifecycleMu.Unlock()
	go func() {
		defer h.fanoutWG.Done()
		defer func() { <-h.fanoutSlots }()
		ctx, cancel := context.WithTimeout(parentCtx, defaultCacheWriteTimeout)
		defer cancel()
		if err := bus.Publish(ctx, channel, payload); err != nil {
			if !errors.Is(err, context.Canceled) {
				h.failedFanout.Add(1)
				if h.consecutiveFanoutFailures.Add(1) == fanoutPublishFailureThreshold {
					slog.Error("websocket fanout publishes are failing; other controllers are not receiving this controller's live events", "err", err)
				} else {
					slog.Warn("failed to publish websocket fanout envelope", "err", err)
				}
			}
			return
		}
		if h.consecutiveFanoutFailures.Swap(0) >= fanoutPublishFailureThreshold {
			slog.Info("websocket fanout publishing recovered")
		}
	}()
}

func (h *Hub) BroadcastJSON(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		slog.Error("failed to marshal broadcast", "err", err)
		return
	}
	h.Broadcast(data)
}

func (h *Hub) BroadcastScopedJSON(testID string, projectID string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		slog.Error("failed to marshal broadcast", "err", err)
		return
	}
	broadcast := newHubBroadcast(data)
	broadcast.testID = strings.TrimSpace(testID)
	broadcast.projectID = strings.TrimSpace(projectID)
	broadcast.broadcastAll = false
	h.broadcastLocal(broadcast)
	h.publishFanout(broadcast)
}

func newHubBroadcast(payload []byte) hubBroadcast {
	var envelope struct {
		Type            string `json:"type"`
		TestID          string `json:"test_id"`
		ProjectID       string `json:"project_id"`
		BroadcastAll    bool   `json:"broadcast_all"`
		DebugSessionID  string `json:"debug_session_id"`
		ReplaySessionID string `json:"replay_session_id"`
	}
	_ = json.Unmarshal(payload, &envelope)
	// Honor the bypass only for a genuinely global, scope-free message. If a payload
	// sets broadcast_all but ALSO carries a test_id/project_id (a misuse that would
	// otherwise leak scoped data to every client), fall back to normal filtering.
	broadcastAll := envelope.BroadcastAll && envelope.TestID == "" && envelope.ProjectID == ""
	debugSessionID := strings.TrimSpace(envelope.DebugSessionID)
	if debugSessionID == "" {
		debugSessionID = strings.TrimSpace(envelope.ReplaySessionID)
	}
	return hubBroadcast{
		payload:        payload,
		testID:         envelope.TestID,
		projectID:      envelope.ProjectID,
		broadcastAll:   broadcastAll,
		debug:          strings.HasPrefix(envelope.Type, "script_debug_"),
		debugProject:   strings.TrimSpace(envelope.ProjectID),
		debugSessionID: debugSessionID,
	}
}

func (h *Hub) ClientCount() int {
	h.clientsMu.RLock()
	defer h.clientsMu.RUnlock()
	return len(h.clients)
}

func (h *Hub) Stats() HubStats {
	if h == nil {
		return HubStats{}
	}
	return HubStats{
		ConnectedClients:       h.ClientCount(),
		DroppedBroadcasts:      h.droppedBroadcasts.Load(),
		DroppedClientMessages:  h.droppedClientMsgs.Load(),
		RejectedClients:        h.rejectedClients.Load(),
		DroppedFanoutPublishes: h.droppedFanout.Load(),
		FailedFanoutPublishes:  h.failedFanout.Load(),
		FanoutPublishFailing:   h.FanoutPublishFailing(),
	}
}

func (h *Hub) ensureTestDropCountersLocked(testID string) *hubTestDropCounters {
	if h.testDrops == nil {
		h.testDrops = make(map[string]*hubTestDropCounters)
	}
	if entry, ok := h.testDrops[testID]; ok {
		return entry
	}
	if len(h.testDrops) >= maxHubTrackedTestDrops {
		for existing := range h.testDrops {
			delete(h.testDrops, existing)
			break
		}
	}
	entry := &hubTestDropCounters{}
	h.testDrops[testID] = entry
	return entry
}

func (h *Hub) recordTestClientDrop(testID string) {
	id := strings.TrimSpace(testID)
	if h == nil || id == "" {
		return
	}
	h.testDropsMu.RLock()
	entry := h.testDrops[id]
	h.testDropsMu.RUnlock()
	if entry == nil {
		h.testDropsMu.Lock()
		entry = h.ensureTestDropCountersLocked(id)
		h.testDropsMu.Unlock()
	}
	entry.droppedClientMsgs.Add(1)
}

func (h *Hub) recordTestBroadcastDrop(testID string) {
	id := strings.TrimSpace(testID)
	if h == nil || id == "" {
		return
	}
	h.testDropsMu.RLock()
	entry := h.testDrops[id]
	h.testDropsMu.RUnlock()
	if entry == nil {
		h.testDropsMu.Lock()
		entry = h.ensureTestDropCountersLocked(id)
		h.testDropsMu.Unlock()
	}
	entry.droppedBroadcasts.Add(1)
}

func (h *Hub) ClearTestDrops(testID string) {
	id := strings.TrimSpace(testID)
	if h == nil || id == "" {
		return
	}
	h.testDropsMu.Lock()
	delete(h.testDrops, id)
	h.testDropsMu.Unlock()
}

// StatsForTest returns client counts and drop totals scoped strictly to testID
// so slow WebSocket subscribers on another run/project cannot stamp drops onto
// an isolated test.
func (h *Hub) StatsForTest(testID, projectID string) HubStats {
	if h == nil {
		return HubStats{}
	}
	id := strings.TrimSpace(testID)
	proj := strings.TrimSpace(projectID)
	connected := 0
	h.clientsMu.RLock()
	for client := range h.clients {
		if client.debugSessionID != "" {
			continue
		}
		if client.testID != "" {
			if client.testID == id {
				connected++
			}
			continue
		}
		if client.projectID == "" || (proj != "" && client.projectID == proj) {
			connected++
		}
	}
	h.clientsMu.RUnlock()

	var droppedBroadcasts, droppedClientMsgs int64
	if id != "" {
		h.testDropsMu.RLock()
		if entry := h.testDrops[id]; entry != nil {
			droppedBroadcasts = entry.droppedBroadcasts.Load()
			droppedClientMsgs = entry.droppedClientMsgs.Load()
		}
		h.testDropsMu.RUnlock()
	}
	return HubStats{
		ConnectedClients:       connected,
		DroppedBroadcasts:      droppedBroadcasts,
		DroppedClientMessages:  droppedClientMsgs,
		RejectedClients:        h.rejectedClients.Load(),
		DroppedFanoutPublishes: h.droppedFanout.Load(),
		FailedFanoutPublishes:  h.failedFanout.Load(),
		FanoutPublishFailing:   h.FanoutPublishFailing(),
	}
}

func (h *Hub) serveWS(w http.ResponseWriter, r *http.Request, testID string, projectID string, authorized ...func() bool) {
	h.serveScopedWS(w, r, testID, projectID, "", "", nil, nil, authorized...)
}

func (h *Hub) serveProjectWS(w http.ResponseWriter, r *http.Request, projectID string, authorized func() bool, debugAuthorized func(context.Context, string) bool, deliveryAuth func(context.Context) bool) {
	h.serveScopedWSWithOptions(w, r, "", projectID, "", "", false, nil, debugAuthorized, deliveryAuth, authorized)
}

func (h *Hub) serveProjectWSWithFanout(w http.ResponseWriter, r *http.Request, projectID string, fanoutBacked bool, authorized func() bool, debugAuthorized func(context.Context, string) bool, deliveryAuth func(context.Context) bool) {
	h.serveScopedWSWithOptions(w, r, "", projectID, "", "", fanoutBacked, nil, debugAuthorized, deliveryAuth, authorized)
}

func (h *Hub) serveProjectWSWithFanoutDetailedAuth(w http.ResponseWriter, r *http.Request, projectID string, fanoutBacked bool, authorizedDetailed func() (bool, bool), debugAuthorized func(context.Context, string) bool, deliveryAuthDetailed func(context.Context) (bool, bool)) {
	h.serveScopedWSWithFullAuthOptions(w, r, "", projectID, "", "", fanoutBacked, nil, debugAuthorized, nil, deliveryAuthFromDetailed(deliveryAuthDetailed), deliveryAuthDetailed, authorizedDetailed, legacyAuthorizedFromDetailed(authorizedDetailed))
}

// serveTestWS binds a test stream to the project it was authorized for.
func (h *Hub) serveTestWS(w http.ResponseWriter, r *http.Request, testID, testProjectID string, authorized func() bool, deliveryAuth func(context.Context) bool) {
	h.serveScopedWSWithOptions(w, r, testID, "", testProjectID, "", false, nil, nil, deliveryAuth, authorized)
}

func (h *Hub) serveTestWSWithFanout(w http.ResponseWriter, r *http.Request, testID, testProjectID string, fanoutBacked bool, authorized func() bool, deliveryAuth func(context.Context) bool) {
	h.serveScopedWSWithOptions(w, r, testID, "", testProjectID, "", fanoutBacked, nil, nil, deliveryAuth, authorized)
}

func (h *Hub) serveTestWSWithDynamicFanout(w http.ResponseWriter, r *http.Request, testID, testProjectID string, fanoutBacked bool, fanoutNeeded func() bool, authorized func() bool, deliveryAuth func(context.Context) bool) {
	h.serveScopedWSWithOptions(w, r, testID, "", testProjectID, "", fanoutBacked, fanoutNeeded, nil, deliveryAuth, authorized)
}

func (h *Hub) serveTestWSWithDynamicFanoutDetailedAuth(w http.ResponseWriter, r *http.Request, testID, testProjectID string, fanoutBacked bool, fanoutNeeded func() bool, authorizedDetailed func() (bool, bool), deliveryAuthDetailed func(context.Context) (bool, bool)) {
	h.serveScopedWSWithFullAuthOptions(w, r, testID, "", testProjectID, "", fanoutBacked, fanoutNeeded, nil, nil, deliveryAuthFromDetailed(deliveryAuthDetailed), deliveryAuthDetailed, authorizedDetailed, legacyAuthorizedFromDetailed(authorizedDetailed))
}

func (h *Hub) serveDebugSessionWS(w http.ResponseWriter, r *http.Request, debugSessionID, projectID string, authorized func() bool, debugAuthorized func(context.Context, string) bool, deliveryAuth func(context.Context) bool) {
	h.serveScopedWSWithOptions(w, r, "", projectID, "", strings.TrimSpace(debugSessionID), false, nil, debugAuthorized, deliveryAuth, authorized)
}

func legacyAuthorizedFromDetailed(fn func() (bool, bool)) func() bool {
	if fn == nil {
		return nil
	}
	return func() bool {
		ok, _ := fn()
		return ok
	}
}

func deliveryAuthFromDetailed(fn func(context.Context) (bool, bool)) func(context.Context) bool {
	if fn == nil {
		return nil
	}
	return func(ctx context.Context) bool {
		ok, _ := fn(ctx)
		return ok
	}
}

func (h *Hub) serveDebugSessionWSWithDetailedAuth(w http.ResponseWriter, r *http.Request, debugSessionID, projectID string, authorizedDetailed func() (bool, bool), debugAuthorized func(context.Context, string) (bool, bool), deliveryAuth func(context.Context) (bool, bool)) {
	var legacyDebug func(context.Context, string) bool
	if debugAuthorized != nil {
		legacyDebug = func(ctx context.Context, proj string) bool {
			ok, _ := debugAuthorized(ctx, proj)
			return ok
		}
	}
	h.serveScopedWSWithFullAuthOptions(w, r, "", projectID, "", strings.TrimSpace(debugSessionID), false, nil, legacyDebug, debugAuthorized, deliveryAuthFromDetailed(deliveryAuth), deliveryAuth, authorizedDetailed, legacyAuthorizedFromDetailed(authorizedDetailed))
}

func (h *Hub) serveScopedWS(w http.ResponseWriter, r *http.Request, testID, projectID, testProjectID, debugSessionID string, debugAuthorized func(context.Context, string) bool, deliveryAuth func(context.Context) bool, authorized ...func() bool) {
	h.serveScopedWSWithOptions(w, r, testID, projectID, testProjectID, debugSessionID, false, nil, debugAuthorized, deliveryAuth, authorized...)
}

func (h *Hub) serveScopedWSWithOptions(w http.ResponseWriter, r *http.Request, testID, projectID, testProjectID, debugSessionID string, fanoutBacked bool, fanoutNeeded func() bool, debugAuthorized func(context.Context, string) bool, deliveryAuth func(context.Context) bool, authorized ...func() bool) {
	h.serveScopedWSWithDetailedOptions(w, r, testID, projectID, testProjectID, debugSessionID, fanoutBacked, fanoutNeeded, debugAuthorized, nil, deliveryAuth, nil, authorized...)
}

func (h *Hub) serveScopedWSWithDetailedOptions(w http.ResponseWriter, r *http.Request, testID, projectID, testProjectID, debugSessionID string, fanoutBacked bool, fanoutNeeded func() bool, debugAuthorized func(context.Context, string) bool, debugAuthorizedDetailed func(context.Context, string) (bool, bool), deliveryAuth func(context.Context) bool, deliveryAuthDetailed func(context.Context) (bool, bool), authorized ...func() bool) {
	var legacyAuth func() bool
	if len(authorized) > 0 {
		legacyAuth = authorized[0]
	}
	h.serveScopedWSWithFullAuthOptions(w, r, testID, projectID, testProjectID, debugSessionID, fanoutBacked, fanoutNeeded, debugAuthorized, debugAuthorizedDetailed, deliveryAuth, deliveryAuthDetailed, nil, legacyAuth)
}

func (h *Hub) serveScopedWSWithFullAuthOptions(w http.ResponseWriter, r *http.Request, testID, projectID, testProjectID, debugSessionID string, fanoutBacked bool, fanoutNeeded func() bool, debugAuthorized func(context.Context, string) bool, debugAuthorizedDetailed func(context.Context, string) (bool, bool), deliveryAuth func(context.Context) bool, deliveryAuthDetailed func(context.Context) (bool, bool), authorizedDetailed func() (bool, bool), authorized func() bool) {
	select {
	case <-h.done:
		http.Error(w, "websocket hub is shutting down", http.StatusServiceUnavailable)
		return
	default:
	}
	select {
	case h.clientSlots <- struct{}{}:
	default:
		h.rejectedClients.Add(1)
		http.Error(w, "websocket client limit reached", http.StatusServiceUnavailable)
		return
	}
	up := h.upgrader()
	conn, err := up.Upgrade(w, r, peerUpgradeResponseHeaders(w))
	if err != nil {
		<-h.clientSlots
		slog.Error("websocket upgrade failed", "err", err)
		return
	}

	authContext, authCancel := context.WithCancel(context.Background())
	client := &Client{
		hub:                     h,
		conn:                    conn,
		send:                    make(chan hubBroadcast, websocketClientSendBuffer),
		testID:                  testID,
		debugSessionID:          strings.TrimSpace(debugSessionID),
		projectID:               projectID,
		testProjectID:           strings.TrimSpace(testProjectID),
		fanoutBacked:            fanoutBacked,
		fanoutNeeded:            fanoutNeeded,
		registered:              make(chan bool, 1),
		authorized:              authorized,
		authorizedDetailed:      authorizedDetailed,
		debugAuthorized:         debugAuthorized,
		debugAuthorizedDetailed: debugAuthorizedDetailed,
		deliveryAuth:            deliveryAuth,
		deliveryAuthDetailed:    deliveryAuthDetailed,
		authContext:             authContext,
		authCancel:              authCancel,
		slotHeld:                true,
	}
	if !client.fanoutBacked && client.fanoutNeeded != nil && client.fanoutNeeded() {
		client.fanoutBacked = true
	}

	select {
	case h.register <- client:
	case <-h.done:
		authCancel()
		client.releaseSlot()
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, "server shutting down"), time.Now().Add(time.Second))
		_ = conn.Close()
		return
	case <-r.Context().Done():
		authCancel()
		client.releaseSlot()
		_ = conn.Close()
		return
	}

	select {
	case accepted := <-client.registered:
		if !accepted {
			return
		}
	case <-h.done:
		authCancel()
		client.releaseSlot()
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, "server shutting down"), time.Now().Add(time.Second))
		_ = conn.Close()
		return
	}

	go client.writePump()
	go client.readPump()
}

func (c *Client) releaseSlot() {
	if c == nil || c.hub == nil || !c.slotHeld {
		return
	}
	c.slotOnce.Do(func() {
		<-c.hub.clientSlots
	})
}

func (c *Client) readPump() {
	defer func() {
		c.authCancel()
		select {
		case c.hub.unregister <- c:
		case <-c.hub.done:
		}
		_ = c.conn.Close()
	}()

	c.conn.SetReadLimit(4096)
	c.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	c.conn.SetPongHandler(func(string) error {
		c.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		return nil
	})

	for {
		_, _, err := c.conn.ReadMessage()
		if err != nil {
			break
		}
	}
}

const (
	debugWSMaxConsecutiveTransientMisses = 3
	debugWSTransientMissGraceWindow      = 10 * time.Second
)

func (c *Client) recordTransientAuthMiss(now time.Time) bool {
	if c.firstTransientAuthAt.IsZero() {
		c.firstTransientAuthAt = now
	}
	c.transientAuthMissCount++
	return c.transientAuthMissCount <= debugWSMaxConsecutiveTransientMisses &&
		now.Sub(c.firstTransientAuthAt) < debugWSTransientMissGraceWindow
}

func (c *Client) resetTransientAuthMisses() {
	c.transientAuthMissCount = 0
	c.firstTransientAuthAt = time.Time{}
}

func (c *Client) writePump() {
	ticker := time.NewTicker(30 * time.Second)
	defer func() {
		ticker.Stop()
		c.authCancel()
		c.conn.Close()
	}()

	for {
		select {
		case <-c.hub.done:
			return
		case msg, ok := <-c.send:
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if !ok {
				c.conn.WriteMessage(websocket.CloseMessage, nil)
				return
			}
			if !msg.debug && c.debugSessionID == "" {
				if c.deliveryAuthDetailed != nil {
					if ok, transient := c.deliveryAuthDetailed(c.authContext); !ok {
						if transient && c.recordTransientAuthMiss(time.Now()) {
							continue
						}
						c.closeRevoked()
						return
					}
					c.resetTransientAuthMisses()
				} else if c.deliveryAuth != nil && !c.deliveryAuth(c.authContext) {
					c.closeRevoked()
					return
				}
			}
			// Revalidate at delivery, not merely at the next ping: debugger
			// events contain raw credentials and can outlive a role revocation
			// while queued. Other clients may continue receiving normal events.
			if ok, transient := c.mayDeliverMessageDetailed(msg); !ok {
				if c.debugSessionID != "" && msg.debug && msg.debugSessionID == c.debugSessionID {
					if transient && c.recordTransientAuthMiss(time.Now()) {
						continue
					}
					c.closeRevoked()
					return
				}
				continue
			} else if c.debugSessionID != "" {
				c.resetTransientAuthMisses()
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, msg.payload); err != nil {
				return
			}

		case <-ticker.C:
			if c.authorizedDetailed != nil {
				if ok, transient := c.authorizedDetailed(); !ok {
					if !transient || !c.recordTransientAuthMiss(time.Now()) {
						c.closeRevoked()
						return
					}
				} else {
					c.resetTransientAuthMisses()
				}
			} else if c.authorized != nil && !c.authorized() {
				c.closeRevoked()
				return
			}
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func (c *Client) closeRevoked() {
	_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "authorization expired or revoked"), time.Now().Add(time.Second))
}

func (c *Client) mayDeliverMessage(msg hubBroadcast) bool {
	ok, _ := c.mayDeliverMessageDetailed(msg)
	return ok
}

func (c *Client) mayDeliverMessageDetailed(msg hubBroadcast) (bool, bool) {
	ctx := c.authContext
	if ctx == nil {
		ctx = context.Background()
	}
	checkDelivery := func() (bool, bool) {
		if c.deliveryAuthDetailed != nil {
			return c.deliveryAuthDetailed(ctx)
		}
		if c.deliveryAuth != nil {
			return c.deliveryAuth(ctx), false
		}
		return true, false
	}
	checkDebug := func() (bool, bool) {
		if c.debugAuthorizedDetailed != nil {
			return c.debugAuthorizedDetailed(ctx, msg.debugProject)
		}
		if c.debugAuthorized != nil {
			return c.debugAuthorized(ctx, msg.debugProject), false
		}
		return false, false
	}
	if c.debugSessionID != "" {
		if !msg.debug || msg.debugSessionID != c.debugSessionID {
			return false, false
		}
		if ok, transient := checkDelivery(); !ok {
			return false, transient
		}
		return checkDebug()
	}
	if !msg.debug {
		return true, false
	}
	return checkDebug()
}
