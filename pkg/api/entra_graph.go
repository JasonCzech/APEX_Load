package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

const graphCredentialEnv = "APEXLOAD_ENTRA_GRAPH_CLIENT_SECRET"

func normalizeEntraGraphSettings(settings *AuthSettings) {
	settings.GraphCredentialType = strings.TrimSpace(settings.GraphCredentialType)
	settings.GraphClientID = strings.ToLower(strings.TrimSpace(settings.GraphClientID))
	settings.GraphClientSecretEnvVar = strings.TrimSpace(settings.GraphClientSecretEnvVar)
	if settings.GraphSyncIntervalSeconds == nil {
		interval := 1800
		settings.GraphSyncIntervalSeconds = &interval
	}
	if settings.GraphCredentialType == "" {
		settings.GraphCredentialType = "client_secret"
	}
	if settings.GraphCredentialType == "client_secret" && settings.GraphClientSecretEnvVar == "" {
		settings.GraphClientSecretEnvVar = graphCredentialEnv
	}
}

func validateEntraGraphSettings(settings AuthSettings) error {
	if settings.GraphSyncIntervalSeconds == nil {
		return errors.New("missing Graph refresh interval")
	}
	if i := *settings.GraphSyncIntervalSeconds; i != 0 && (i < 300 || i > 7200) {
		return errors.New("Graph sync interval must be zero or 300 to 7200 seconds")
	}
	if !settings.GraphEnabled {
		return nil
	}
	if canonicalEntraGUID(settings.GraphClientID) == "" {
		return errors.New("Graph requires an explicit application client ID")
	}
	switch settings.GraphCredentialType {
	case "client_secret", "workload_identity":
		return nil
	default:
		return errors.New("Graph credential type must be client_secret or workload_identity")
	}
}

func entraGraphCloud(value string) (cloud.Configuration, string) {
	switch value {
	case "usgov":
		return cloud.AzureGovernment, "https://graph.microsoft.us"
	case "china":
		return cloud.AzureChina, "https://microsoftgraph.chinacloudapi.cn"
	default:
		return cloud.AzurePublic, "https://graph.microsoft.com"
	}
}

// Auth and Graph requests both use a bounded transport with redirect policies.
// The Graph base URL comes only from the closed cloud configuration.
type entraGraphClient struct {
	base       string
	credential azcore.TokenCredential
	http       *http.Client
}

type entraGraphError struct {
	code  string
	retry time.Duration
	// appWide marks a failure that applies to every user, not just this one:
	// Graph back-pressure (429, or 503/504 with Retry-After) or a failure to
	// obtain or use the shared application token (token request error, 401).
	// Scheduled refresh then pauses for everyone instead of failing each user.
	appWide bool
}

func (e *entraGraphError) Error() string { return e.code }

func (s *Server) entraGraphClient(settings AuthSettings, generation int64) (*entraGraphClient, error) {
	secret := os.Getenv(settings.GraphClientSecretEnvVar)
	file := os.Getenv("AZURE_FEDERATED_TOKEN_FILE")
	key := entraTokenHash(fmt.Sprintf("%d\x00%s\x00%s", generation, secret, file))
	s.entraGraphMu.Lock()
	defer s.entraGraphMu.Unlock()
	if key == s.entraGraphKey && s.entraGraph != nil {
		return s.entraGraph, nil
	}
	config, base := entraGraphCloud(settings.EntraCloud)
	httpClient := newOIDCHTTPClient()
	opts := azcore.ClientOptions{Cloud: config, Transport: httpClient}
	var credential azcore.TokenCredential
	var err error
	switch settings.GraphCredentialType {
	case "client_secret":
		if strings.TrimSpace(secret) == "" {
			return nil, &entraGraphError{code: "credential_unavailable", appWide: true}
		}
		credential, err = azidentity.NewClientSecretCredential(settings.EntraTenantID, settings.GraphClientID, secret,
			&azidentity.ClientSecretCredentialOptions{ClientOptions: opts, DisableInstanceDiscovery: true})
	case "workload_identity":
		if file == "" {
			return nil, &entraGraphError{code: "credential_unavailable", appWide: true}
		}
		credential, err = azidentity.NewWorkloadIdentityCredential(&azidentity.WorkloadIdentityCredentialOptions{
			ClientOptions: opts, TenantID: settings.EntraTenantID, ClientID: settings.GraphClientID, TokenFilePath: file, DisableInstanceDiscovery: true,
		})
	default:
		return nil, &entraGraphError{code: "credential_unavailable", appWide: true}
	}
	if err != nil {
		return nil, &entraGraphError{code: "credential_unavailable", appWide: true}
	}
	s.entraGraph = &entraGraphClient{base: base, credential: credential, http: httpClient}
	s.entraGraphKey = key
	return s.entraGraph, nil
}

func (g *entraGraphClient) request(ctx context.Context, method, path string, query url.Values, body []byte, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	token, err := g.credential.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{g.base + "/.default"}})
	if err != nil {
		return &entraGraphError{code: "credential_unavailable", appWide: true}
	}
	target := g.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return &entraGraphError{code: "unavailable"}
	}
	req.Header.Set("Authorization", "Bearer "+token.Token)
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.http.Do(req)
	if err != nil {
		return &entraGraphError{code: "unavailable"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			// The shared app token was rejected; this is not specific to one user.
			return &entraGraphError{code: "credential_unavailable", appWide: true}
		case http.StatusForbidden:
			return &entraGraphError{code: "permission_denied"}
		case http.StatusTooManyRequests:
			return &entraGraphError{code: "throttled", retry: graphRetryAfter(resp.Header.Get("Retry-After")), appWide: true}
		case http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			// Graph also signals service-wide throttling with 503/504 + Retry-After.
			if retryAfter := resp.Header.Get("Retry-After"); retryAfter != "" {
				return &entraGraphError{code: "unavailable", retry: graphRetryAfter(retryAfter), appWide: true}
			}
			return &entraGraphError{code: "unavailable"}
		default:
			return &entraGraphError{code: "unavailable"}
		}
	}
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(out); err != nil {
		return &entraGraphError{code: "invalid_response"}
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return &entraGraphError{code: "invalid_response"}
	}
	return nil
}

// maxGraphRetryAfter caps how long one Retry-After can pause refresh. Graph
// normally asks for seconds; an outsized value (up to a day was accepted) would
// stop refresh for every user until their group evidence expired.
const maxGraphRetryAfter = 10 * time.Minute

func graphRetryAfter(value string) time.Duration {
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return min(time.Duration(seconds)*time.Second, maxGraphRetryAfter)
	}
	if date, err := http.ParseTime(value); err == nil && date.After(time.Now()) {
		return min(time.Until(date), maxGraphRetryAfter)
	}
	return time.Minute
}

func (g *entraGraphClient) groups(ctx context.Context, oid string) ([]string, error) {
	if canonicalEntraGUID(oid) != oid {
		return nil, &entraGraphError{code: "invalid_object_id"}
	}
	var response struct {
		Value []string `json:"value"`
		Next  string   `json:"@odata.nextLink"`
	}
	if err := g.request(ctx, http.MethodPost, "/v1.0/users/"+oid+"/getMemberGroups", nil, []byte(`{"securityEnabledOnly":true}`), &response); err != nil {
		return nil, err
	}
	if response.Value == nil || response.Next != "" || len(response.Value) > 11000 {
		return nil, &entraGraphError{code: "invalid_response"}
	}
	for i, value := range response.Value {
		response.Value[i] = canonicalEntraGUID(value)
		if response.Value[i] == "" {
			return nil, &entraGraphError{code: "invalid_response"}
		}
	}
	return response.Value, nil
}

type entraDirectoryPickerItem struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	UPN         string `json:"user_principal_name,omitempty"`
}

func (g *entraGraphClient) search(ctx context.Context, resource, term string) ([]entraDirectoryPickerItem, error) {
	escaped := strings.ReplaceAll(term, "'", "''")
	filter := "startswith(displayName,'" + escaped + "')"
	selectFields := "id,displayName"
	if resource == "users" {
		filter = "(" + filter + " or startswith(userPrincipalName,'" + escaped + "'))"
		selectFields += ",userPrincipalName"
	} else {
		filter += " and securityEnabled eq true"
	}
	query := url.Values{"$top": {"25"}, "$filter": {filter}, "$select": {selectFields}}
	var response struct {
		Value []struct{ ID, DisplayName, UserPrincipalName string } `json:"value"`
	}
	if err := g.request(ctx, http.MethodGet, "/v1.0/"+resource, query, nil, &response); err != nil {
		return nil, err
	}
	out := make([]entraDirectoryPickerItem, 0, min(len(response.Value), 25))
	for _, entry := range response.Value[:min(len(response.Value), 25)] {
		if id := canonicalEntraGUID(entry.ID); id != "" {
			out = append(out, entraDirectoryPickerItem{ID: id, DisplayName: entry.DisplayName, UPN: entry.UserPrincipalName})
		}
	}
	return out, nil
}

type entraGraphStore interface {
	EntraGraphFresh(context.Context, storage.EntraDirectory, string, time.Time) (bool, error)
	NextEntraGraphSequence(context.Context, int64) (int64, error)
	ListEntraGraphWork(context.Context, storage.EntraDirectory, time.Time, time.Duration, int) ([]storage.EntraGraphUser, error)
	PublishEntraGraphRefresh(context.Context, storage.EntraGraphRefresh) error
	RequestEntraGraphSync(context.Context, int64, string, time.Time) (string, error)
	EntraGraphSyncStatus(context.Context, storage.EntraDirectory, time.Time) (storage.EntraGraphStatus, error)
	FinishEntraGraphSync(context.Context, storage.EntraDirectory, time.Time, string, string, uint64) error
}

func entraGraphInterval(settings AuthSettings) time.Duration {
	return time.Duration(*settings.GraphSyncIntervalSeconds) * time.Second
}

func entraGraphFreshness(settings AuthSettings) time.Duration {
	interval := entraGraphInterval(settings)
	if interval == 0 {
		return 45 * time.Minute
	}
	return interval + 15*time.Minute
}

func (s *Server) observeEntraGraphLogin(ctx context.Context, settings AuthSettings, login *storage.EntraLogin) {
	login.Observations = login.Observations[1:] // Graph owns group evidence in this mode.
	store, ok := s.store.(entraGraphStore)
	if !ok {
		login.GroupUnavailable = true
		return
	}
	if fresh, err := store.EntraGraphFresh(ctx, login.Directory, login.ObjectID, login.Now); err == nil && fresh {
		return
	}
	snapshot, err := s.observeEntraGraphGroups(ctx, store, settings, login.Directory.Generation, login.ObjectID)
	if err != nil {
		login.GroupUnavailable = true
		return
	}
	login.Observations = append(login.Observations, snapshot)
}

func (s *Server) observeEntraGraphGroups(ctx context.Context, store entraGraphStore, settings AuthSettings, generation int64, oid string) (storage.EntraObservation, error) {
	now := time.Now().UTC()
	snapshot := storage.EntraObservation{Kind: "graph_group", IssuedAt: now, ExpiresAt: now.Add(entraGraphFreshness(settings))}
	var err error
	snapshot.Sequence, err = store.NextEntraGraphSequence(ctx, generation)
	if err != nil {
		return snapshot, err
	}
	graph, err := s.entraGraphClient(settings, generation)
	if err != nil {
		return snapshot, err
	}
	snapshot.ExternalIDs, err = graph.groups(ctx, oid)
	snapshot.Available = err == nil
	return snapshot, err
}

func (s *Server) refreshEntraGraph(parent context.Context, now time.Time) {
	ctx, cancel := context.WithTimeout(parent, 50*time.Second)
	defer cancel()
	store, ok := s.store.(entraGraphStore)
	if !ok {
		return
	}
	settings, generation, err := resolveEntraAuthority(ctx, s.authSettingsForRequest(), s.store)
	if err != nil || !isEntraAuth(settings) || !settings.GraphEnabled {
		return
	}
	lease, owner, term := "", "", uint64(0)
	if s.runner.durableExecutionFence {
		sequence, holder, _, err := s.runner.generatorExecutionClaim()
		if err != nil || holder == "" {
			return
		}
		lease, owner, term = s.runner.executionLeaseName(), holder, sequence
	}
	if until := s.entraGraphBackoff(); time.Now().Before(until) {
		return // Graph asked every caller to back off; skip this tick entirely.
	}
	directory := entraDirectory(settings, generation)
	interval := entraGraphInterval(settings)
	seen := make(map[string]struct{})
	for ctx.Err() == nil {
		users, err := store.ListEntraGraphWork(ctx, directory, time.Now().UTC(), interval, entraGraphRefreshBatch)
		if err != nil {
			return
		}
		fresh := users[:0:0]
		for _, user := range users {
			if _, done := seen[user.ID]; !done {
				seen[user.ID] = struct{}{}
				fresh = append(fresh, user)
			}
		}
		if len(fresh) == 0 {
			break
		}
		if stop := s.refreshEntraGraphBatch(ctx, store, settings, directory, fresh, lease, owner, term); stop {
			return
		}
		if len(users) < entraGraphRefreshBatch {
			break
		}
	}
	if ctx.Err() != nil {
		return
	}
	_ = store.FinishEntraGraphSync(ctx, directory, time.Now().UTC(), lease, owner, term)
}

const (
	// One tick drains as many due users as fit in its budget, in batches, with a
	// bounded number of concurrent Graph calls. A single sequential batch of 100
	// capped refresh at ~100 users/minute, so group evidence expired mid-session
	// for large signed-in populations even while Graph was healthy.
	entraGraphRefreshBatch       = 100
	entraGraphRefreshConcurrency = 8
	// Per-user errors that retrying soon cannot fix (403 missing consent, a
	// malformed object ID) back off longer so the leader does not call Graph for
	// every affected user every minute. It stays well inside the group-evidence
	// window (interval + 15 min) so a fixed consent still refreshes users before
	// their evidence expires; a manual sync retries them immediately. Shared
	// token failures are app-wide pauses instead (see entraGraphError.appWide).
	entraGraphPermanentRetry = 5 * time.Minute
)

func entraGraphPermanentError(code string) bool {
	switch code {
	case "permission_denied", "invalid_object_id":
		return true
	}
	return false
}

func (s *Server) entraGraphBackoff() time.Time {
	s.entraGraphMu.Lock()
	defer s.entraGraphMu.Unlock()
	return s.entraGraphBackoffUntil
}

func (s *Server) extendEntraGraphBackoff(until time.Time) {
	s.entraGraphMu.Lock()
	defer s.entraGraphMu.Unlock()
	if until.After(s.entraGraphBackoffUntil) {
		s.entraGraphBackoffUntil = until
	}
}

// refreshEntraGraphBatch refreshes users with at most entraGraphRefreshConcurrency
// Graph calls in flight. It reports stop=true when the tick must end: the auth
// generation or leadership changed, or Graph reported an application-wide
// failure (throttling or a shared token failure), which also starts the
// shared backoff.
func (s *Server) refreshEntraGraphBatch(ctx context.Context, store entraGraphStore, settings AuthSettings, directory storage.EntraDirectory,
	users []storage.EntraGraphUser, lease, owner string, term uint64) bool {
	var (
		wg sync.WaitGroup
		// Graph reads run concurrently; publishes are serialized. They contend on
		// the same auth fence anyway, and on SQLite concurrent write transactions
		// that read first can fail with SQLITE_BUSY_SNAPSHOT and drop a refresh.
		publishMu sync.Mutex
		stopped   atomic.Bool
		slots     = make(chan struct{}, entraGraphRefreshConcurrency)
	)
	for _, user := range users {
		if ctx.Err() != nil || stopped.Load() {
			break
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(user storage.EntraGraphUser) {
			defer wg.Done()
			defer func() { <-slots }()
			if stopped.Load() {
				return
			}
			snapshot, err := s.observeEntraGraphGroups(ctx, store, settings, directory.Generation, user.ObjectID)
			if snapshot.Sequence == 0 {
				return
			}
			// Record the attempt at the time the Graph read started, so a manual
			// sync requested while this read was in flight is not marked complete
			// with data fetched before the request.
			refresh := storage.EntraGraphRefresh{Directory: directory, User: user, Observation: snapshot, Now: snapshot.IssuedAt,
				LeaseName: lease, LeaseOwnerID: owner, LeaseGeneration: term}
			refresh.RetryAt = refresh.Now
			if err != nil {
				refresh.ErrorCode = "unavailable"
				delay := time.Minute
				var graphErr *entraGraphError
				if errors.As(err, &graphErr) {
					refresh.ErrorCode = graphErr.code
					delay = max(delay, graphErr.retry)
					if entraGraphPermanentError(graphErr.code) {
						delay = max(delay, entraGraphPermanentRetry)
					}
					if graphErr.appWide {
						// Not this user's failure: pause everyone, and record nothing per
						// user so the failure is not stamped on users who were never read
						// (which would also make an open manual sync stop counting them).
						s.extendEntraGraphBackoff(time.Now().UTC().Add(delay))
						stopped.Store(true)
						return
					}
				}
				refresh.RetryAt = refresh.Now.Add(delay)
			}
			publishMu.Lock()
			err = store.PublishEntraGraphRefresh(ctx, refresh)
			publishMu.Unlock()
			if errors.Is(err, storage.ErrEntraGenerationChanged) {
				stopped.Store(true)
			}
		}(user)
	}
	wg.Wait()
	return stopped.Load()
}

func (s *Server) handleSearchEntraGroups(w http.ResponseWriter, r *http.Request) {
	s.handleSearchEntraDirectory(w, r, "groups")
}

func (s *Server) handleSearchEntraUsers(w http.ResponseWriter, r *http.Request) {
	s.handleSearchEntraDirectory(w, r, "users")
}

func (s *Server) handleSearchEntraDirectory(w http.ResponseWriter, r *http.Request, resource string) {
	settings, directory, ok := s.requireEntraDirectory(w, r)
	if !ok {
		return
	}
	if !currentUserCanManageUserBindings(r, s.store) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if !settings.GraphEnabled {
		writeError(w, http.StatusNotImplemented, "graph_not_configured")
		return
	}
	term := strings.TrimSpace(r.URL.Query().Get("search"))
	if len(term) < 2 || len(term) > 128 || strings.ContainsAny(term, "\x00\r\n") {
		writeError(w, http.StatusBadRequest, "search must be between 2 and 128 characters")
		return
	}
	if !s.allowEntraDirectorySearch(w, r) {
		return
	}
	graph, err := s.entraGraphClient(settings, directory.Generation)
	if err == nil {
		items, lookupErr := graph.search(r.Context(), resource, term)
		if lookupErr == nil {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, map[string]any{"items": items})
			return
		}
	}
	writeError(w, http.StatusServiceUnavailable, "Graph directory search is unavailable")
}

func (s *Server) allowEntraDirectorySearch(w http.ResponseWriter, r *http.Request) bool {
	if s.cache == nil {
		return true
	}
	const limit = 30
	actor, _ := AuthenticatedUserFromContext(r.Context())
	if actor == nil {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return false
	}
	allowed, remaining, err := s.cache.AllowRateLimit(r.Context(), "entra-directory-search:"+entraTokenHash(actor.Subject), limit, time.Minute)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Graph directory search is unavailable")
		return false
	}
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
	if !allowed {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "Graph directory search rate limit exceeded")
	}
	return allowed
}

func (s *Server) handleGetEntraGraphStatus(w http.ResponseWriter, r *http.Request) {
	settings, directory, ok := s.requireEntraDirectory(w, r)
	if !ok {
		return
	}
	if !settings.GraphEnabled {
		writeError(w, http.StatusNotImplemented, "graph_not_configured")
		return
	}
	store, ok := s.store.(entraGraphStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "Graph sync storage unavailable")
		return
	}
	status, err := store.EntraGraphSyncStatus(r.Context(), directory, time.Now().UTC())
	if err != nil {
		writeDirectoryMutationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleRequestEntraGraphSync(w http.ResponseWriter, r *http.Request) {
	settings, directory, ok := s.requireEntraDirectory(w, r)
	if !ok {
		return
	}
	if !settings.GraphEnabled {
		writeError(w, http.StatusNotImplemented, "graph_not_configured")
		return
	}
	store, ok := s.store.(entraGraphStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "Graph sync storage unavailable")
		return
	}
	id, err := store.RequestEntraGraphSync(r.Context(), directory.Generation, uuid.NewString(), time.Now().UTC())
	if err != nil {
		writeDirectoryMutationError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"request_id": id})
}
