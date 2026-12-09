# WP2.4 Design Note: Owner Routing, 1-Hop Authenticated Peer Forwarding, Streams & Internal Commands

Status: Revised after `Model: "pro"` adversarial review (addressing C1–C4, H1–H5, M1–M4, L1–L2)

## 1. Scope and Phase Boundary (`WP2.4` vs `WP2.5` vs `WP2.6`)
When multi-controller scale-out (`APEXLOAD_CONTROLLER_SCALE_OUT=true`) is enabled:
- Public Ingress routes all external paths to the single Service `apexload-controller` (`WP2.3`), so any controller pod (`primary`, `worker`, or `standby`) can receive any HTTP request or WebSocket upgrade.
- Each controller routes non-`any` requests **at most one hop** (`hop == 0 -> hop == 1`) over an HMAC-authenticated peer channel (`A6/Q7`). A verified `hop >= 1` request MUST NEVER forward again (`503 controller_routing_loop`, Scenario 11).
- **Phase step boundaries respected cleanly**:
  - **`WP2.4` (this work package)**: builds the 5-class route table, HMAC peer envelope, 1-hop `ReverseProxy`, stream routing (`fanoutSubscribed`), original IP/scheme propagation, deadline/body-limit handling, and `/internal/v1/commands/{command}`. Because `migration 106` (`replay_session_leases.execution_slot`) ships in **`WP2.5`** and shared Redis collector/AI state ships in **`WP2.6`**:
    - In `WP2.4`, `routeClassSessionCreate` and `routeClassSessionOwner` resolve to slot **`0` (`primary`)** (matching `-active` Ingress routing while plugging cleanly into `WP2.5`'s placement & `LookupReplaySessionLeaseContext` hooks without requiring non-existent schema columns in `WP2.4`).
    - In `WP2.4`, process-local monitoring/AI/cluster endpoints (`collectors/{id}/heartbeat`, `collectors/{id}/metrics`, `DELETE .../collectors/{id}`, `ai/agent/chat`) are pinned to **`routeClassPrimary`** so multi-pod requests do not split in-memory state; **`WP2.6`** promotes `collectors/{id}/heartbeat`, `collectors/{id}/metrics`, `DELETE .../collectors/{id}`, and `ai/agent/chat` to `routeClassAny` once moved to `CacheBackend` (Redis).

---

## 2. Seven Route Classes & Zero-Unclassified Enforcement (`pkg/api/route_classes.go`)

Every handler mounted on `s.mux` MUST have an explicit `routeClass` in `routeClassificationTable` (or `.withRouteClass(...)`):

| Class | Meaning | Routing Target in `WP2.4` (`+ WP2.5` / `WP3.4`) | Local Fallback / Terminal Rules |
| --- | --- | --- | --- |
| `routeClassAny` | Stateless reads, OIDC/local/Entra auth handshakes, webhooks, health/readiness/version, controllers list, shared-store CRUD, collector/AI routes (`WP2.6`), `/api/v1/ws` (Redis fan-out), `/metrics`, SPA assets | Local pod | Always local |
| `routeClassPrimary` | Slot `0` coordination: test/CI creation, capacity previews (`estimate`, `preflight`), prepared starts (`A4`), project-local live tables (`A4`), execution plans, capacity timeslots & bind, fleet/pool/cluster/compute-target mutations & slot-0 inventory/capacity views (`fleet/alerts`, `fleet/capacity`, `fleet/load-zones`, `fleet/provisioner`, `system/inventory`, `system/services`, `system/restarts/capabilities`), ELK inspections, archive retention apply, project delete, proxy-recorded script save attestation (`POST /api/v1/scripts`, `PUT /api/v1/scripts/{id}`, `POST /api/v1/scripts/import/commit-batch`), HTTP proxy recorder (`P6`), system restarts, `execution-readiness`, plus cross-slot browser recorder discovery (`sessions`, `storage-states`, `devices`, `install`) | Slot `0` (`storage.ExecutionLeaseName`) | `GET /api/v1/system/execution-readiness` falls back locally if slot `0` has no live peer so probes/clients still get a valid `503 ExecutionReadinessResponse` |
| `routeClassTestOwner` | Test-scoped active control & live-state endpoints (`/api/v1/tests/{id}/*`, `DELETE /api/v1/tests/{id}`, `PATCH /api/v1/tests/{id}/move`, `POST /api/v1/ci/runs/{id}/abort`, `GET /api/v1/tests/{id}/stream`) | `tests.execution_slot` (resolving `{id}` by BOTH `id` and `ref_key` via `UNION ALL` rank query) | **Terminal** tests (`COMPLETE`, `FAILED`, `ABORTED`): `DELETE`/`move` route to **slot `0`** (`Scenario 24`); durable reads (`live-tables*` reads, `messaging-progress`, `metrics`, `native-series`, `groups/*/runtime-settings`, `groups/*/parameters`, `inputs`, and `/stream`) serve locally (without forwarding); live-only evidence/finalize/control routes (`errors/evidence`, `transactions/live/{event_id}`, `finalize`, `ci/runs/{id}/abort`, `telemetry/client-render`, slot-fenced controls) route to `test.executionSlot` whenever a live holder exists for that slot, else fallback locally (`errors/evidence`, `transactions/live`) or to slot `0` (where slot `0` handles `finalize`, idempotent `ci/runs/{id}/abort`, and never stamps `X-APEXLoad-Owner-Mismatch: 1`). Unknown IDs route to slot `0` (`403` masking). `/stream` serves locally when `s.isFanoutHealthy()` (`A5`). |
| `routeClassSessionCreate` | Creating live script-debug, classic-replay, browser-replay, or browser-recorder sessions (incl. `debug/concurrency/preflight`) | Lowest-load `accepting` non-draining slot below `placement_threshold` (`>= 1` preferred, fallback `0`; returns `503` when open slots are all saturated/`>= placement_threshold`/draining) | Synchronous single-shot `scripts/replay` (unleased) & `scripts/import/recorder/replay` follow `WP2.5` placement/lease rules |
| `routeClassSessionOwner` | Session-scoped reads, controls, exports, and debug/preview endpoints (`/script-debug/sessions/{session_id}*`, `/replay/sessions/{session_id}*`, `/browser-replay/sessions/{session_id}*`, `/browser-recorder/sessions/{id}*`, `browser-to-http/preview`, `diagnose-replay`) | Owning `replay_session_leases.execution_slot` | **Never** fail retained `GET` reads/HAR/evidence/export with `410/409 session_host_lost` when local durable artifacts exist (`RetainedReadLocalFallback` + post-sweep save-locator fallback). Active controls and swept/dead-host reads without durable fallback return `410 session_host_lost` (only after caller auth succeeds!). |
| `routeClassGeneratorOwner` | Per-generator inspection & tunnel/evacuation/drain endpoints (`/api/v1/generator-gateway/connect`, `/api/v1/system/generators/drain`, `/api/v1/fleet/generators/{id}/*` with `PeeksGeneratorTarget`) | Assigned `ExecutionSlot` of the target generator (`execution_targets` / `reverse_generator_owners`, or slot `0` when primary-owned) | Fails closed (`503`) if owning slot holder is unreachable or unowned |
| `routeClassPoolOwner` | Generator pool lifecycle/allocation endpoints (`/api/v1/fleet/pools/{id}/*` with `PeeksPoolID`) | Assigned `ExecutionSlot` of the target pool (preferring primary `0` for pool configuration mutations when primary-fenced) | Preserves pool-slot affinity across dynamic worker pools |

### 2.1 Preserving AST Route Discovery, OpenAPI, & Middleware Ordering (`M1`)
`pkg/api/openapi_gen.go` and `pkg/api/route_registry_test.go` impose strict AST & test constraints:
1. **Modular route catalogs (`pkg/api/route_registry*.go`)**:
   - Keep `newPublicAPIRoute`, `newAuthenticatedAPIRoute`, and `newSpecializedAPIRoute` signatures and `http.HandlerFunc(s.handleX)` binders completely unchanged (`TestModularRouteHandlerIdentityMatchesBoundHandler`).
   - Add an optional `routeWrap func(apiRouteSpec, http.Handler) http.Handler` field on `apiRouteMiddlewareStack` (`nil` in unit tests so `TestRegisterAPIRouteCatalogPreservesMiddlewareOrder` keeps exact `["cors", "log", "auth", "handler"]` ordering!).
   - Inside `registerAPIRouteCatalog`, when `stack.routeWrap != nil`: wrap `stack.routeWrap(...)` OUTSIDE `withAPIRouteRequestTimeout` (`stack.cors(stack.log(stack.routeWrap(route, withAPIRouteRequestTimeout(inner, route.RequestTimeout))))`) so forwarded calls are never capped at `10s` by a `browserResourceDeadlineRoute` timeout on `hop == 0`!
2. **Direct `s.mux.Handle` routes in `pkg/api/server.go`**:
   - Keep `s.mux.Handle("METHOD /path", cors(log(s.withOwnerRouting("METHOD /path", auth(...)))))` (method name `withOwnerRouting` does NOT end in `Auth`, avoiding `chainAuthMiddlewareName`'s pre-order AST trap at `openapi_gen.go:1960-1981`, while wrapping `http.HandlerFunc(s.handleX)` inside `auth` and placing `withOwnerRouting` AFTER `cors` & `log` and BEFORE `auth`).
   - Note: `cors` on `hop == 0` answers `OPTIONS` preflights (`204`) locally and validates `Origin` before `withOwnerRouting`. On `WebSocket` routes (no `cors`), `log` runs around `withOwnerRouting(pattern, auth(handler))`.
   - `routeClassAny` routes in `server.go` either wrap inside `s.withPeerEnvelope(http.HandlerFunc(...))` or rely on `s.peerVerifyMiddleware` in `httpServer` (both idempotent via context key) and appear in `routeClassificationTable` as `routeClassAny` (including conditional desktop routes `POST /api/v1/desktop/browser-downloads`, `GET /desktop/bootstrap`, `GET /desktop/download`).
3. **Zero-Unclassified Verification (`TestAllControllerRoutesClassified`)**:
   - Discover all routes via `discoverControllerRoutes("server.go")` (filtering out non-controller bridge routes `/api/v1/bridge/pair` & `/api/v1/bridge/status` per `openapi_gen.go:381-386`) PLUS runtime non-documented mux patterns (`OPTIONS /api/`, `/`, `/internal/v1/commands/{command}`, `/desktop/bootstrap`, `/desktop/download`, `/metrics`) and fail the test if **any** route lacks an explicit classification in `routeClassificationTable` / `.withRouteClass(...)`!

### 2.2 Complete Verified Route Classification (`845` Catalog Routes + Runtime Routes)
Verified against `docs/api-endpoint-catalog.json`:
- **`routeClassPrimary`**:
  - Tests/CI create, capacity previews & prepared starts: `POST /api/v1/tests`, `POST /api/v1/tests/estimate`, `POST /api/v1/tests/preflight`, `POST /api/v1/tests/import`, `POST /api/v1/ci/runs`, `GET /api/v1/tests/{id}/preparation`, `POST /api/v1/tests/{id}/preparation`, `DELETE /api/v1/tests/{id}/preparation`
  - Project delete & project live tables (`A4`): `DELETE /api/v1/projects/{id}`, `GET/POST /api/v1/projects/{id}/live-tables`, `GET .../live-tables/{tableID}`, `GET .../rows`, `GET .../export`, `POST .../mutations`, `POST .../lifecycle`, `POST .../save-as-pool`
  - Fleet, cloud, execution-targets & domain deployment-targets:
    - `GET /api/v1/fleet/alerts`, `GET /api/v1/fleet/capacity`, `GET /api/v1/fleet/load-zones`, `GET /api/v1/fleet/provisioner`, `GET /api/v1/system/inventory`, `GET /api/v1/system/services`, `GET /api/v1/system/restarts/capabilities`, `PATCH /api/v1/fleet/alerts/{id}/ack`, `POST/PUT/PATCH/DELETE` on `/api/v1/fleet/generators*`, `/api/v1/fleet/pools*` (incl. `GET /api/v1/fleet/pools/{id}/allocation/preflight`), `/api/v1/fleet/provision-requests*`
    - `POST/PUT/DELETE` on `/api/v1/system/clusters*` (plus `POST /api/v1/system/clusters/test` and `POST /api/v1/system/clusters/{id}/test` due to process-local `s.clusterProbes` throttle)
    - `POST /api/v1/system/cloud-connections`, `PUT /api/v1/system/cloud-connections/{id}`, `DELETE /api/v1/system/cloud-connections/{id}`, `POST /api/v1/system/cloud-connections/{id}/test`, `POST /api/v1/system/execution-targets`, `PUT /api/v1/system/execution-targets/{id}`, `DELETE /api/v1/system/execution-targets/{id}`, `POST /api/v1/system/execution-targets/{id}/test`, `PUT /api/v1/system/deployment-targets/{id}`, `DELETE /api/v1/system/deployment-targets/{id}`
  - Capacity & Execution Plans:
    - `POST /api/v1/capacity/timeslots`, `POST /api/v1/capacity/timeslots/availability`, `PUT /api/v1/capacity/timeslots/{id}`, `DELETE /api/v1/capacity/timeslots/{id}`, `POST /api/v1/capacity/timeslots/{id}/approve`, `POST /api/v1/capacity/timeslots/{id}/bind`, `POST /api/v1/capacity/timeslots/{id}/reject`
    - `POST /api/v1/execution-plans`, `PUT /api/v1/execution-plans/{id}`, `DELETE /api/v1/execution-plans/{id}`, `POST /api/v1/execution-plans/{id}/runs`, `POST /api/v1/execution-plans/{id}/runs/{runId}/stop`, `POST /api/v1/execution-plans/{id}/schedules`, `POST /api/v1/execution-plans/{id}/schedules/preview`, `PUT /api/v1/execution-plans/{id}/schedules/{schedule_id}`, `DELETE /api/v1/execution-plans/{id}/schedules/{schedule_id}`, `POST /api/v1/execution-plans/{id}/schedules/{schedule_id}/occurrences/{occurrence_id}/resolve`, `POST /api/v1/execution-plans/{id}/approvals/{approval_id}/approve`, `POST /api/v1/execution-plans/{id}/approvals/{approval_id}/reject`
  - Scenario schedules: keep read/CAS-safe `POST .../schedules/preview`, `DELETE .../schedules/{schedule_id}` (and remove the dead `errNotExecutionLeader` branch in `handleDeleteScenarioSchedule`), `DELETE .../occurrences/{occurrence_id}`, `POST .../approvals/{approval_id}/(approve|reject)` as `routeClassAny`; route `POST /api/v1/scenarios/{id}/schedules`, `PUT .../schedules/{schedule_id}`, `POST .../occurrences/{occurrence_id}/resolve` to `routeClassPrimary`
  - Monitoring / Retention / System control:
    - `POST /api/v1/projects/{id}/monitoring/elk-connections/{connection_id}/inspections`, `GET /api/v1/projects/{id}/monitoring/elk-connections/{connection_id}/inspections/{operation_id}`, `DELETE /api/v1/projects/{id}/monitoring/elk-connections/{connection_id}/inspections/{operation_id}`
    - `POST /api/v1/archives/retention/apply` (`.../plan` is read-only `routeClassAny`)
    - `PATCH /api/v1/system/generators/drain`, `POST /api/v1/system/restarts`, `GET /api/v1/system/execution-readiness` (local fallback if slot `0` absent)
  - Proxy recorder (`P6`) & gateway: `/api/v1/recorder`, `/api/v1/recorder/*`, `GET /api/v1/generator-gateway/connect` (Phase 2 slot `0`)
  - Browser recorder host-bound tools (Phase 2 / until pool-wide): `GET /api/v1/browser-recorder/devices`, `GET/POST /api/v1/browser-recorder/install`, `GET /api/v1/browser-recorder/storage-states`, `GET /api/v1/browser-recorder/sessions`
  - Pre-`WP2.6` process-local endpoints (moved to `routeClassAny` in `WP2.6`): `POST /api/v1/monitoring/collectors/{id}/heartbeat`, `GET /api/v1/monitoring/collectors/{id}/metrics`, `DELETE /api/v1/monitoring/collectors/{id}`, `POST /api/v1/ai/agent/chat`
  - Single-shot synchronous unleased replay: `POST /api/v1/scripts/replay`, `POST /api/v1/scripts/{id}/replay`
- **`routeClassTestOwner`**:
  - `DELETE /api/v1/tests/{id}`, `PATCH /api/v1/tests/{id}/move` (slot `0` when terminal; active slot when active)
  - `POST /api/v1/tests/{id}/start`, `stop`, `abort`, `pause`, `resume`, `interrupted-stop/resolve`, `runtime-adjustments/preview`, `telemetry-policy-segments`, `telemetry/client-render`, `live-tables/{tableID}/finalize`
  - `PATCH /api/v1/tests/{id}/vusers`, `goal-targets`, `duration`, `runtime-adjustments`
  - `GET/PUT/PATCH` on `/api/v1/tests/{id}/groups/{group}/runtime-settings`, `groups/{group}/parameters`, `GET /api/v1/tests/{id}/inputs`
  - `GET /api/v1/tests/{id}/live-tables`, `GET /api/v1/tests/{id}/live-tables/{tableID}/rows`, `GET /api/v1/tests/{id}/live-tables/{tableID}/export`, `GET /api/v1/tests/{id}/errors/evidence`, `GET /api/v1/tests/{id}/transactions/live/{event_id}`, `GET /api/v1/tests/{id}/messaging-progress`, `GET /api/v1/tests/{id}/metrics`, `POST /api/v1/tests/{id}/native-series`
  - `POST /api/v1/ci/runs/{id}/abort` (maps CI run `{id}` -> test ID)
  - `GET /api/v1/tests/{id}/stream` (local if terminal, local if owner, local if `s.isFanoutHealthy()`, else 1-hop forward)
- **`routeClassSessionCreate`**:
  - `POST /api/v1/scripts/replay/sessions`, `POST /api/v1/scripts/{id}/replay/sessions`
  - `POST /api/v1/scripts/debug/sessions`, `POST /api/v1/scripts/{id}/debug/sessions`
  - `POST /api/v1/scripts/debug/concurrency/preflight`, `POST /api/v1/scripts/{id}/debug/concurrency/preflight`
  - `POST /api/v1/scripts/browser-replay/sessions`, `POST /api/v1/scripts/{id}/browser-replay/sessions`
  - `POST /api/v1/browser-recorder/sessions`
  - `POST /api/v1/scripts/import/recorder/replay` (`browserReplay.Start` creates a replay session; routed as `sessionCreate` once `WP2.5` adds `browserReplay` leases, slot `0` in `WP2.4`)
- **`routeClassSessionOwner`**:
  - `/api/v1/script-debug/sessions/{session_id}*` (active controls fail `410/409 session_host_lost` on dead host in `WP2.5`; `GET .../export` falls back locally on retained DB/FS if host gone)
  - `/api/v1/replay/sessions/{session_id}*` (same)
  - `/api/v1/browser-replay/sessions/{session_id}*` (`pause`/`resume`/`stop` fail `session_host_lost` on dead host in `WP2.5`; `GET` session/HAR/evidence fall back locally to `service.ReplaySessionFor` retained artifacts!)
  - `/api/v1/browser-recorder/sessions/{id}*`
  - `POST /api/v1/scripts/browser-to-http/preview` (peeks `replay_session_id`), `POST /api/v1/scripts/{id}/diagnose-replay` (peeks `replay_session_id`) -> **AFTER** `Content-Length` check & `preflightAuthenticateForForward`, read bounded body preserving `*http.MaxBytesError` (also update `handleDiagnoseScriptReplay` at `handlers_script_recording.go:154-156` to return `413` on `*http.MaxBytesError` like `decodeJSONBody`), extract `replay_session_id`, reset `r.Body` + set `r.GetBody` for safe 1-shot `409` retry, and resolve owning slot (fallback slot `0`).
- **`routeClassAny`**: all remaining catalog routes (noting that two-step `routeClassAny` import flows avoid `memoryImportDraftOwner()` process-local fallback when a wrapping key is configured; Helm/Kustomize/production scale-out deployments require `APEXLOAD_WRAPPING_MASTER_KEY` or `APEXLOAD_WRAPPING_KEY_VAULT_KEY_ID` alongside RWX `importAssets`) + `GET /api/v1/ws`, `GET /metrics`, `/desktop/*`, `OPTIONS /api/`, `/`, `POST /internal/v1/commands/{command}`.

---

## 3. Server Pipeline, `MaxBytesError` & Deadline Extensions (`C3, C4, H1, H3`)

```
s.httpServer:
  telemetry.HTTPMiddleware
    -> s.peerVerifyMiddleware        (idempotent; strips X-APEXLoad-Peer-* & Connection-smuggled names)
    -> securityHeadersMiddleware     (sees verifiedPeerContext + X-Forwarded-Proto)
    -> bodyLimitMiddleware           (wraps r.Body in MaxBytesReader; also pre-checks ContentLength)
    -> s.mux
        -> Route Chain:
             cors (sets Vary: Origin once) -> log -> withOwnerRouting -> auth/ciAuth/specialized -> handler
```
*(In unit tests calling `s.mux.ServeHTTP(w, r)` directly, `withOwnerRouting` / `withPeerEnvelope` calls the idempotent `s.ensurePeerVerified(r)` helper first so untrusted `X-APEXLoad-Peer-*` headers are still stripped & verified.)*

### 3.1 `bodyLimitMiddleware` + `MaxBytesError` (`C3`)
- On `hop == 0` when forwarding:
  1. Check explicit `r.ContentLength > requestMaxBodyBytes(r)` before preflight auth -> write `413 Request Entity Too Large` immediately.
  2. During streaming inside `httputil.ReverseProxy`: inspect errors in `ErrorHandler` using `var maxErr *http.MaxBytesError; errors.As(err, &maxErr)`. When triggered, **NEVER** evict `slotPeerCache`, log at debug/info (not upstream outage), and return `413 Request Entity Too Large`.

### 3.2 `hop == 0` Deadlines on Forwarded Requests (`H3`)
Because `s.httpServer` enforces `apiServerReadTimeout = 15s` and `apiServerWriteTimeout = 60s` (`server.go:1040-1059`):
- Before handing a forwarded request (`hop == 0`, after preflight auth succeeds) to `httputil.ReverseProxy`:
  - **WebSocket upgrade (`isWebSocketUpgradeRequest(r)`)**: clear BOTH deadlines (`SetReadDeadline(time.Time{})`, `SetWriteDeadline(time.Time{})`) via `http.NewResponseController(w)`.
  - **HTTP requests**: call `extendForwardedPeerDeadlines(w, r)`:
    - Extends `ReadDeadline` on large-upload mutating routes via `grantLargeUploadWindow(w, r)` (`5m`).
    - Extends `WriteDeadline` on ALL forwarded requests (`GET` exports like `/live-tables/{tableID}/export`, `/recorder/{id}/export`, `/browser-recorder/sessions/{id}/export`, `/browser-replay/sessions/{session_id}/har|evidence`, AND `<= 8 MiB` slow `POST`s like `scripts/replay`, `ai/agent/chat`, non-multipart `tests/import`) to at least `5m + 15s` (honoring any tighter caller `r.Context().Deadline()`), preventing `hop == 0`'s `60s` timeout from killing valid upstream streams!

### 3.3 Side-Effect-Free Preflight Caller Auth on `hop == 0` (`H1`)
Whenever `hop == 0` determines a request must be **forwarded** to another pod (OR rejected with `session_host_lost` on `routeClassSessionOwner` in `WP2.5`), run `s.preflightAuthenticateForForward(w, r, authProfile)` BEFORE `grantLargeUploadWindow`, deadline extension, forwarding, or host-loss errors (preventing any unauthenticated body-limit extension or pre-auth session existence oracle):
1. `routeAuthPublic`: no caller auth required (`health`, `execution-readiness`, `generator-gateway/connect`); for `POST /api/v1/monitoring/collectors/{id}/heartbeat`, require non-empty `extractAPIKey(r)` on `hop == 0` (reject missing token `401` locally without streaming) AND special-case `maxCollectorHeartbeatBytes` (`256 KiB`) directly inside `requestMaxBodyBytes` (`pkg/api/middleware.go:1185-1202`) so it stays outside RBAC `route_catalog.go` (`intentionallyPublicAPIRoutes`).
2. `routeAuthCI`: check `extractCIBearer(r)` -> `s.verifyCIBearer(raw)`; if invalid -> `401` + audit denial, NO body read. If absent -> fall through to generic auth below.
3. `routeAuthGeneric` / `routeAuthSpecialized`:
   - Resolve settings with `authMiddlewareOptions{localAuthGeneration: s.activeLocalAuthGeneration, debugAuthSettings: s.debugHTTPAuthSettings}.requestSettings(r, s.authSettingsForRequest, s.store)` so `isRawScriptDebugRequest(r)` matches route policy (`middleware.go:263-291`). On store/config failure (`settingsErr != nil`), return `503 "authentication settings unavailable"` without writing audit events.
   - Check `devPreviewResolutionForRequest` and `isAuthBypassMode`.
   - Else call read-only `resolveRequestAuthPreflight(r, current, s.store, opts.localAuthGeneration())`:
     - Uses read-only `lookupAuthenticatedUserFromAPIKey` (**no** `UpdateServiceAccountLastUsed` write).
     - Calls `applyLocalUserBindingsAtGenerationReadOnly` (**no** `bootstrapFirstAdmin` insert, **no** `UpdateUserIdentitySeen` / `UpdateLegacyUserIdentitySeen` write).
     - Calls `authenticatedUserFromLocalSessionReadOnly` / `resolveLocalSessionReadOnly` for `authModeLocal` (**no** `userIdentitySeenThrottle` mutation or `UpdateUserIdentitySeen` DB write) while validating `opts.localAuthGeneration()`.
   - **Never** calls `enforceServiceAccountRateLimit`, **never** calls `enforceIdempotencyKey`, **never** calls `ProjectLookup` (`r.Body` untouched!), and **never** calls `recordAuthLogin`.
   - On auth failure -> `s.recordAuthDenial(r, authResolution{}, http.StatusUnauthorized, err.Error())` + `401` without reading `r.Body`.
4. **Forwarded Header Deduplication (`H-R2-1`, `L-3`)**:
   - Propagate `X-Request-ID`: `requestLoggingMiddleware` (`pkg/api/request_logging.go`) stores `requestID` on context; `ReverseProxy.Rewrite` sets `pr.Out.Header.Set("X-Request-ID", reqID)` so `hop == 1` adopts the exact same `X-Request-ID` instead of minting a second UUID.
   - In `corsMiddleware`, append `Vary: Origin` only if `"Origin"` is not already present.
   - In `ReverseProxy.ModifyResponse` (runs BEFORE `rw.WriteHeader` on both HTTP responses and `101` WebSocket upgrades): merge `"Vary"` at token granularity (removing tokens already present in `rw.Header()["Vary"]` so future forwarded `Vary` tokens are preserved without duplicating `"Origin"`), and delete from `res.Header` any single-value header already set on `rw.Header()` by `hop == 0`'s middleware (`X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`, `Content-Security-Policy`, `Strict-Transport-Security`, `X-Request-ID`, and `Access-Control-Allow-*` / `Access-Control-Expose-Headers` / `Access-Control-Max-Age`), while copying `Strict-Transport-Security` via `rw.Header().Set` if absent. This guarantees **zero** duplicate `Access-Control-Allow-*`, security, `Vary`, or `X-Request-ID` header lines on forwarded HTTP and `101` responses.

---

## 4. Authenticated 1-Hop Peer Envelope & Key Ring (`pkg/api/peer_auth.go`, `H5, L1`)

- **Headers**:
  - `X-APEXLoad-Peer-Hop: "1"`
  - `X-APEXLoad-Peer-Timestamp`: decimal Unix UTC seconds
  - `X-APEXLoad-Peer-Key-ID`: `"active"` or `"previous"`
  - `X-APEXLoad-Peer-Source-Controller`: sender `s.controllerID`
  - `X-APEXLoad-Peer-Orig-Remote-Addr`: `requestSourceIP(r)` (fallback normalized host/IP) observed on `hop == 0`
  - `X-APEXLoad-Peer-Orig-Proto`: `"https"` or `"http"` observed on `hop == 0`
  - `X-APEXLoad-Peer-Signature`: hex HMAC-SHA256
- **Header Stripping & Smuggling Defense**:
  - `peerVerifyMiddleware` / `ensurePeerVerified` extracts raw `X-APEXLoad-Peer-*` headers, checks `Connection` header tokens for any smuggled `X-APEXLoad-Peer-*` names, strips ALL `X-APEXLoad-Peer-*` headers from `r.Header` (and any `Connection` tokens matching them), and if ANY `X-APEXLoad-Peer-*` header was present:
    - Fails closed with `401 invalid_peer_signature` unless `s.scaleOutEnabled` is true AND signature verifies against `active` or `previous` key within `±60s` clock skew AND `hop == "1"` AND non-empty `SourceController != s.controllerID`.
- **Unambiguous Canonical Format computed POST-`Rewrite` (`H5, L1`)**:
  - Sign `pr.Out` *after* `pr.SetURL(targetURL)` so signed path/query (`urlPathAndQuery(u)` = `u.EscapedPath()` + optional `"?" + u.RawQuery`) matches `r.URL` parsed on `hop == 1` 1-for-1 regardless of `%2F`/encoding/double-slash normalization!
  - Length-prefixed encoding (no delimiter injection):
    ```
    "apexload-peer-v1\n" +
    lenPrefixed(method) + lenPrefixed(pathAndQuery) + lenPrefixed(hop) +
    lenPrefixed(timestamp) + lenPrefixed(keyID) + lenPrefixed(sourceController) +
    lenPrefixed(origRemoteAddr) + lenPrefixed(origProto)
    ```
    where `lenPrefixed(s) = fmt.Sprintf("%d:%s\n", len(s), s)`.
- **Key Ring Hot-Reload & Scheme Config (`C2`, `M-R2-3`)**:
  - Add `PeerScheme string` (`""`, `"http"`, `"https"`, from `APEXLOAD_CONTROLLER_PEER_SCHEME`) to `config.ControllerScaleOutConfig` (`pkg/config/scaleout.go`), wired via `cmd/controller/main.go` -> `api.ServerConfig`.
  - Peer scheme defaults to `cfg.ScaleOutPeerScheme` (`APEXLOAD_CONTROLLER_PEER_SCHEME`), else `"http"`. If `PeerScheme=https` is explicitly configured in-cluster, internal peer certificates must carry the pod IP SAN matching `controller_instances.internal_addr` (plus optional system trust roots / `APEXLOAD_CONTROLLER_PEER_CA_FILE` when configured).
  - `peerKeyRingStore`: stats `PeerKeyFile` (throttled `1s` on normal lookups and `1s` on HMAC-miss `forceReload`) and reloads `Active` + `Previous` cleanly via `config.ReadPeerKeyRingFile`, retaining previous valid ring on transient atomic-rename read errors (while accepting unrotated peers stamping `keyID=active` with `ring.Previous`).

---

## 5. Original IP & TLS/Scheme Propagation Without Breaking OIDC / Local / Entra / PaaS (`C4, H5, M3, M-R2-3`)

Keep two non-conflicting helpers so direct/Ingress `X-Forwarded-Proto: https` in OIDC/Local/Entra/PaaS deployments works identically while spoofed proxy headers never bypass strict CORS/cookie checks:
1. **`verifiedPeerContext`** (`hop == 1` only): stores `{SourceController, OrigRemoteAddr, OrigProto}`.
2. **`requestSourceIP(r *http.Request) net.IP`** (`auth_resolution.go`), **`authDenialRemoteHost(r)`** (`audit_auth_events.go`), **`clientErrorReporter(r)`** (`client_error_reports.go`), and **`logHTTPRequest`** (`request_logging.go:245`): return/log verified `OrigRemoteAddr` IP/host when `verifiedPeerFromContext(r.Context())` is present.
3. **`recorderClientIsLocal(r)`** (`handlers_recorder.go`): returns `true` if `s.desktopMode`; if `verifiedPeerFromContext(r.Context())` is present, **ALWAYS** returns `false` (cross-pod peer traffic cannot connect to a controller-local loopback recorder proxy even if the client used `localhost` port-forwarding).
4. **TLS / Scheme helpers**:
   - `requestDirectOrPeerTLS(r *http.Request) bool`: returns `r.TLS != nil || (verifiedPeer && peer.OrigProto == "https")`.
   - `evaluateOriginPolicyWithAuth` (`security.go`) & `localAuthCookieSecure` (`auth_local.go`): keep `trustedProxyGateConfigured(*auth) && trustedProxyRequestAllowed(r, *auth)` checking `X-Forwarded-Proto` (which uses `requestSourceIP` = `OrigRemoteAddr` on `hop == 1`!), AND replace bare `r.TLS != nil` with `requestDirectOrPeerTLS(r)`. Update `originAllowed` / `evaluateOriginPolicy` callers (`middleware.go:980`, `websocket.go:94`) to ensure `auth` is consistently passed whenever available.
   - `securityHeadersMiddleware` (`middleware.go:1227`), `githubCallbackURL` (`github_oauth.go`), `apexloadRunURL` (`powerbi_publish.go`), `confluenceReportURL` (`confluence_publish.go`): keep existing `X-Forwarded-Proto: https` support untouched and replace bare `r.TLS != nil` with `requestDirectOrPeerTLS(r)`.
   - `reverseGatewayRequestSecure` (`generator_gateway.go:273`): calls updated `localAuthCookieSecure(r, settings)` OR keeps `envBool(reverseGatewayTrustForwardedEnv) && githubForwardedProto(r.Header.Get("X-Forwarded-Proto")) == "https"` 100% intact!
   - When `hop == 0` sets `OrigProto`: `"https"` if `r.TLS != nil || (r.URL != nil && r.URL.Scheme == "https")`, else `"http"`. Inside `ReverseProxy.Rewrite` (AFTER `pr.SetURL(targetURL)`), explicitly restore `pr.Out.Host = pr.In.Host` and preserve `X-Forwarded-For`, `X-Forwarded-Host`, `X-Forwarded-Proto`, `Forwarded`, and `X-APEXLoad-Proxy-Secret` verbatim from `pr.In.Header` (Go's stdlib `ReverseProxy` strips forwarding headers before `Rewrite`, so explicit restoration is required).

---

## 6. Owner Resolution, Cache, `409` Invalidation & Stream Fan-Out (`C2, H2, H4, H-R2-2..4, M-R2-1, M2, M3, L-R2-1`)

1. **Per-Slot Lease Observer (`C2`, `H-R2-2`)**:
   - Replace single `s.observeExecutionLease()` assumption with `s.observeExecutionLeaseForSlot(slot int) *ExecutionLeaseObservation` backed by `s.executionLeaseViewsMu sync.Mutex` + `s.executionLeaseViews map[int]*executionLeaseObserver` (`slot 0` aliases/delegates smoothly).
   - Add `invalidate()` and `observeLeaseFresh(l, leaseName)` on `executionLeaseObserver`, plus `s.invalidateExecutionLeaseForSlot(slot)` and `s.observeExecutionLeaseForSlotFresh(slot)` so `409 X-APEXLoad-Owner-Mismatch: 1` bypasses the `1s` cache (`executionLeaseObservationMaxAge`) on immediate retry.
2. **Dialect-Neutral Live Fan-Out Flag (`C2`)**:
   - Add `fanoutSubscribed atomic.Bool` + `func (s *Server) isFanoutHealthy() bool` on `Server` (`server.go`). Set `true` inside `runCacheFanout` right when `s.cache.Subscribe` succeeds (`L3013`), and clear (`false`) when `relayCacheFanout` returns or `ctx` cancels.
3. **Owner Resolution (`C2`)**:
   - `slot -> (controllerID, peerURL)`:
     - Look up `storage.ExecutionLeaseNameForSlot(slot)` via `s.observeExecutionLeaseForSlot(slot)` (or `Fresh` during retry). Require `obs.State == executionLeaseStateHeld` and non-empty `obs.Holder` (controller ID parsed via `executionLeaseHolderIdentity`).
     - If `obs.Holder == s.controllerID` -> handle locally (**never self-forward**).
     - Query `store.ListLiveControllerInstancesContext(ctx)` for `inst.ID == obs.Holder`, validating `inst.InternalAddr` (`pkg/storage/controller_instances.go:20`) with `net.SplitHostPort` (host non-empty and non-unspecified; port valid `1..65535`).
   - Also harden `Server.controllerInternalAddress()` (`pkg/api/controller_load.go:353-373`) so when `host == ""` or `ip.IsUnspecified()` and `APEXLOAD_POD_IP` is unset, it uses `"127.0.0.1"` + port instead of returning unroutable `":8080"`.
4. **All `409` Slot-Mismatch Sites + `503` Retry Contract (`H4, H-1, H-2, H-R2-2, H-R2-3, M-R2-1, M3, L-2, L-4, Round5 H-1/H-2/M-1/M-2/L-1, Round6`)**:
   - Introduce `writeOwnerSlotMismatchConflict(w http.ResponseWriter, message string)` setting `w.Header().Set("X-APEXLoad-Owner-Mismatch", "1")` + `writeError(w, http.StatusConflict, message)` and terminal-aware variants `writeControlSlotOrLeaderErrorForTest(w, testStatus, slot, defaultStatus, err)` / `writeStopErrorForTest(...)` / `writeTestGroupSettingsErrorForTest(...)`, fetching `(testStatus, slot)` via `s.runner.GetTestSummary(id)` (`tests.go:31-37`, avoiding cloning stored terminal metric history) at call sites that lack `test` in scope (`handlers.go:541, 759, 782, 805, 823, 1832, 1890, 1933, 1962`, `handlers_test_group_settings.go:2480-2488, 2578-2586`, `ci_runs.go:872`, `handlers.go:1977`, preserving existing errors when `!ok`), and routing ALL genuine wrong-controller slot/primary `409` responses through them:
     - `handlers.go:49, 60, 541, 745, 759, 782, 805, 823, 849, 878, 984-1011, 1748-1776, 1832, 1890, 1933, 1962, 1985`:
       - `handleDeleteTest` (`:849`/`878`): hoist BOTH `test.executionSlot` and `isTerminalTestStatus(test.Status)` outside the `if` scope.
       - `handleMoveTest` (`:1748-1776`): require `if !s.requireExecutionLeader(w) { return }` (standby -> `503 not_execution_leader`), then compute `exemptSlotZeroTerminal := s.runner.runnerExecutionSlot() == 0 && isTerminalTestStatus(test.Status)` and if `s.runner.leadership != nil && !exemptSlotZeroTerminal && test.executionSlot != s.runner.runnerExecutionSlot()`, return `writeOwnerSlotMismatchConflict(w, errWrongExecutionSlot.Error())` (active worker-slot tests on slot `>= 1` remain rejected by `ErrMoveActiveWorkerTest` until `WP3.3`).
       - `handleGetLiveErrorEvidence` (`handlers.go:984-1011`) and `handleGetLiveTransactionDetail` (`handlers_live_transactions.go:8-25`): check `test, ok := s.runner.GetTestSummary(id)` (`!ok` -> `404`); when `!isTerminalTestStatus(test.Status) && s.runner.leadership != nil`: require `s.requireExecutionLeader(w)` and, if `test.executionSlot != s.runner.runnerExecutionSlot()`, return `writeOwnerSlotMismatchConflict(w, errWrongExecutionSlot.Error())` so stale non-owner pods never falsely return `200 {"evidence": []}` or `404` for an active test!
       - `handleApplyRuntimeAdjustment` (`:1985`): set `X-APEXLoad-Owner-Mismatch: 1` ONLY when `(errors.Is(err, errWrongExecutionSlot) || errors.Is(err, errPrimarySlotRequired))` and not exempt under the slot-0 terminal rule while keeping its `{error, preview}` JSON body.
     - `telemetry_client_render.go:200-214` (`handleReportClientRender` / `liveStageRecorder`): enforce `test.executionSlot == tr.runnerExecutionSlot()` when non-terminal and stamp `X-APEXLoad-Owner-Mismatch: 1` on slot mismatch (keeping plain `409` at `:211` when truly terminal).
     - `ci_runs.go:877, 922` (including `errWrongExecutionSlot` returned by `AbortCIRunAsActor` at `:922` using `writeOwnerSlotMismatchConflict`), `preparation.go:170` (keep `preparation.go:231` — Q4 `"test preparations require primary execution slot 0"` enforced on slot `0` — as plain `409` **WITHOUT** `X-APEXLoad-Owner-Mismatch: 1`!), `handlers_live_tables.go:450` (updated per terminal slot-0 finalization steps below), `handlers_projects.go:742, 759-769` (mapping post-lock `errPrimarySlotRequired` from `deleteProjectDurably` at `:888-889` with `writeOwnerSlotMismatchConflict`), `handlers_test_group_settings.go:2398, 2480-2488, 2578-2586`, `telemetry_policy_segments_handlers.go:46, 72`, `handlers_execution_plans.go:54, 98, 177, 238, 268, 282, 1319, 1418`, `handlers_execution_plan_approvals.go:55`, `handlers_execution_plan_schedules.go:36, 121, 157`, `handlers_schedule_occurrence_resolution.go:74` (splitting `case errors.Is(err, errPrimarySlotRequired): writeOwnerSlotMismatchConflict(...)` OUT of `errScheduleConcurrentChange` / `errScheduleOccurrenceNotResolvable` so domain `409` conflicts are never turned into `503`), `interrupted_run_resolution.go:677-680` (`handleResolveInterruptedRun`), `handlers_project_live_tables.go:139-140` (`errProjectLiveTablesPrimaryOnly`).
     - Update AST/doc checks alongside the new helpers: update `pkg/api/openapi_contract_infer.go:1276-1290` (`writeControlSlotOrLeaderErrorForTest` reading `defaultStatus` from `call.Args[3]`, `writeStopErrorForTest`, `writeTestGroupSettingsErrorForTest`, and `writeOwnerSlotMismatchConflict` -> `409`) plus `pkg/api/openapi_run_stop_contract.go`, and add any new lease/predicate-referencing files to `docs/plans/multi-controller-scale-out/wp2-2-lease-and-predicate-classification.md` (`TestWP22ClassificationCoversAllLeaseAndPredicateFiles`).
   - **Terminal Cross-Slot Exceptions on Slot `0` (`Critical`, `H-2`, `H-R2-3`, `M-3`, `Round5 H-2/M-1`, `Round6 H-1/M-2`)**:
     - When `s.runner.runnerExecutionSlot() == 0 && isTerminalTestStatus(test.Status)`:
       - `handleDeleteTest` (`handlers.go:848-855, 878-881`): check `checkTestDeletionAllowedBeforeExternalSync` (`LeaseFencedDeleteActive`/`Fenced` -> `errWrongExecutionSlot`) and `deleteTestDurable` (`LeaseFencedDeleteActive` -> `errWrongExecutionSlot`; note `deleteStoredTest` at `persistence.go:3369` maps `LeaseFencedDeleteFenced` to `errNotExecutionLeader`). When `test.executionSlot > 0`, do **NOT** stamp `X-APEXLoad-Owner-Mismatch: 1` on that `409` (slot `0` is the rightful handler; `hop == 0` surfaces `409` cleanly).
       - `handleFinalizeLiveTable` (`handlers_live_tables.go:450, 508-546` + `pkg/storage/live_tables.go:173-186, 262-302`):
         1. Require `if !s.requireExecutionLeader(w) { return }` before `:450`.
         2. Update `:450` itself to `exemptSlotZeroTerminal := s.runner.runnerExecutionSlot() == 0 && isTerminalTestStatus(test.Status)`; when `s.runner.leadership != nil && test.executionSlot != s.runner.runnerExecutionSlot() && !exemptSlotZeroTerminal`, fail via `writeOwnerSlotMismatchConflict(w, errWrongExecutionSlot.Error())`.
         3. When `exemptSlotZeroTerminal && test.executionSlot > 0`: verify `!s.slotHasLiveHolder(test.executionSlot)` upfront (if a live worker holds `test.executionSlot`, fail via `writeOwnerSlotMismatchConflict(w, errWrongExecutionSlot.Error())`).
         4. Inside `ClaimLiveTable` (`live_tables.go:262-302`), query `(testStatus, actualSlot)` from `tests WHERE id=?` via a plain `SELECT` **without** `FOR UPDATE` (preserving PostgreSQL lock ordering vs `DeleteTestIfLeaseHeld`). Compute:
            - When `expectedSlot == 0 && r.State == "closed" && isTerminalRunStatus(testStatus) && actualSlot > 0`: look up `leaseName, err := ExecutionLeaseNameForSlot(actualSlot)` (return `err` on failure) and `held, err := schedulerLeaseUnexpiredInTx(tx, tx.dialect, leaseName)` (return `err` on failure), setting `slotZeroTerminalAdopt = !held`.
            - Also handle **revived-worker reclaim** (`revivedWorkerReclaim := expectedSlot > 0 && actualSlot == expectedSlot && r.State == "closed" && isTerminalRunStatus(testStatus) && r.OwnerLeaseName == ExecutionLeaseName`): if slot `0` adopted the closed table while slot `actualSlot` was down and then crashed or failed audit before retry when slot `actualSlot` revived (`wp2-4` routes retries to `actualSlot`), allow the active slot-`N` holder to reclaim `owner_lease_name = term.LeaseName, owner_id = term.OwnerID, owner_generation = term.Generation` (so `FinalizeLiveTable`'s `lockLiveTable` succeeds idempotently when options match or fails `ErrLiveTableConflict` if options differ).
            - When `slotZeroTerminalAdopt || revivedWorkerReclaim` is true, bypass BOTH line `288` (`r.OwnerGeneration > term.Generation || (r.OwnerGeneration == term.Generation && r.OwnerID != term.OwnerID)`) AND line `294` (`r.OwnerLeaseName != term.LeaseName`) while updating `owner_lease_name = term.LeaseName, owner_id = term.OwnerID, owner_generation = term.Generation`.
         5. At `handlers_live_tables.go:514-518` (`ClaimLiveTable` error) AND `:542-546` (`FinalizeLiveTable` error): preserve the best-effort `_ = s.completeRequiredAuditOperation(...)` cleanup at `:543` ahead of returning any error so fenced races never leave orphaned `"pending"` audit rows. Whenever `errors.Is(err, storage.ErrLiveTableFenced)`: first check `!s.runner.isExecutionLeader()` -> `writeNotExecutionLeader(w, "", nil)` (`503 not_execution_leader` on mid-handler lease loss); else if `exemptSlotZeroTerminal && test.executionSlot > 0 && s.slotHasLiveHolderFresh(test.executionSlot)` (bypassing `executionLeaseObservationMaxAge` via `s.observeExecutionLeaseForSlotFresh` so sub-second live-worker races are never masked by step 3's cached observation) -> `writeOwnerSlotMismatchConflict(w, errWrongExecutionSlot.Error())`; else return `409 "live table owner changed"` (keeping `:544` `"live table output was already finalized with different options"` for non-fencing conflicts such as `ErrLiveTableConflict`).
       - `handleAbortCIRun` (`ci_runs.go:877, 911`): evaluate `ciRunTerminal(test.Status)` BEFORE `checkTestExecutionSlot` ONLY when `s.runner.runnerExecutionSlot() == 0` (after running CI claims/service-account authz at `:881-896`), so workers never return `200 OK` for slot-`0` terminal CI runs and slot `0` answers idempotent `200 OK` on dead-worker terminal CI runs!
       - All other slot-fenced `routeClassTestOwner` handlers (`move`, `start`, `stop`, `abort`, `pause`, `resume`, `vusers`, `goal-targets`, `duration`, `runtime-adjustments*`, `telemetry-policy-segments`, `interrupted-stop/resolve`, `groups/{group}/parameters|runtime-settings`): when `runnerExecutionSlot() == 0 && isTerminalTestStatus(test.Status)` (scaled-down worker slot fallback), do **NOT** stamp `X-APEXLoad-Owner-Mismatch: 1` on `errWrongExecutionSlot`, letting slot `0` surface the normal `409`/idempotent response cleanly instead of false `503 primary_controller_unavailable`.
   - **Never leak `409 X-APEXLoad-Owner-Mismatch: 1` & Streaming-Safe Interceptor (`Scenario 11`, `Round5 H-1`, `Round6 M-1`)**:
     - On `hop == 0`, wrap `w` inside `withOwnerRouting` with a streaming-safe `ownerRoutingResponseWriter` (delegating `http.Flusher`, `http.Hijacker`, and `Unwrap() http.ResponseWriter`):
       1. Snapshot `preAttemptHeaders := w.Header().Clone()` before attempt 1 (`hop == 0`), preserving outer middleware headers (`X-Request-ID`, CORS, security headers) while isolating handler-written headers.
       2. For non-mismatch responses, `WriteHeader`/`Write`/`Flush` deletes `X-APEXLoad-Owner-Mismatch` *before* committing headers to the underlying `ResponseWriter` (and `Hijack()` strips `X-APEXLoad-Owner-Mismatch` before delegating `Hijack()` so headers are never leaked externally).
       3. Whenever either **local execution** OR **peer forwarding** (`ModifyResponse` returning sentinel `errPeerOwnerMismatch` after draining/closing `res.Body` when `res.StatusCode == 409 && res.Header.Get("X-APEXLoad-Owner-Mismatch") == "1"`) produces a `409` with `X-APEXLoad-Owner-Mismatch: 1`, `ownerRoutingResponseWriter` intercepts & discards the `409` without committing it, restores `w.Header()` back to `preAttemptHeaders` (eliminating attempt-1 `X-RateLimit-*`/`Cache-Control`/`Content-Type` duplication on retry), invalidates `slotPeerCache` and `s.executionLeaseViews[slot]`, and re-resolves `LookupTestRoutingInfoContext` (if `routeClassTestOwner`) + `observeExecutionLeaseForSlotFresh(slot)`:
          - Retry eligibility requires: `(safeMethod && (r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 || r.GetBody != nil)) || r.ContentLength == 0 || r.GetBody != nil` (noting `bodyLimitMiddleware` wraps `r.Body` in `http.MaxBytesReader` even when `r.ContentLength == 0`). When resetting `r.Body` for attempt 2: `if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 { r.Body = http.NoBody } else { ... invoke r.GetBody() }` (failing over to `503` if `GetBody()` errors).
          - If the freshly resolved target changed (`local <-> peer`, or new `(newControllerID, newPeerURL)` != failed peer) AND the request is retryable as above, retry **once** (`hop == 1` against the new owner, or locally if `newControllerID == s.controllerID`).
          - Otherwise (unchanged target, local mismatch whose freshly re-resolved target still resolves locally / has no live peer, or non-retryable body), write retryable `503`:
            - Target slot `0` (`primary` or fallback to slot `0`): `503`, `Retry-After: 2`, `code: "primary_controller_unavailable"` (matching Q10 `README.md:532`).
            - Target worker slot `>= 1`: `503`, `Retry-After: 1`, `code: "owner_controller_unavailable"`.
5. **Test Routing Resolution (`M2, H2, H-R2-4, H-2, M-2, L-R2-1, L-3`)**:
   - Add `LookupTestRoutingInfoContext(ctx, idOrRefKey)` returning `(id, executionSlot, status, exists, error)` using the exact two-probe `UNION ALL ... ORDER BY match_rank LIMIT 1` pattern from `getTestByIDOrRefKeyQuery` (`pkg/storage/sqlite_tests.go:916-939`, avoiding SQLite full table scans & `id` vs `ref_key` ambiguity).
   - **Terminal test (`COMPLETE`, `FAILED`, `ABORTED`)**:
     - `DELETE /api/v1/tests/{id}` & `PATCH /api/v1/tests/{id}/move` -> route to slot `0` (`Scenario 24`).
     - Durable reads (`live-tables*` reads, `messaging-progress`, `metrics`, `native-series`, `groups/{group}/runtime-settings`, `groups/{group}/parameters`, `inputs`, `/stream`) -> serve locally (without forwarding).
     - Live-only evidence (`GET .../errors/evidence`, `GET .../transactions/live/{event_id}`), `POST .../telemetry/client-render`, `POST .../live-tables/{tableID}/finalize`, `POST /api/v1/ci/runs/{id}/abort`, and remaining slot-fenced `routeClassTestOwner` controls -> route to `test.executionSlot` whenever a live holder exists for `test.executionSlot` (including slot `0`), else fallback locally (`errors/evidence`, `transactions/live`) or to slot `0` (following the slot-`0` terminal rules above).
   - **Active/non-terminal test** -> route to `test.executionSlot` (`0` if `0`).
   - **Unknown ID** -> route to slot `0` (preserving `403` masking on owner).

---

## 7. Internal Peer Commands (`/internal/v1/commands/{command}`, `L2, M-3, L-1`)

- Unconditionally mounted on `s.mux` (`POST /internal/v1/commands/{command}`) outside `/api/v1/` (so `documentedRoute()` excludes it from OpenAPI & Ingress checks).
- Wrapped with `peerVerify` + `log` + bounded body size cap (64 KiB default; larger cap for `execute-start-grant`, `reserve-run-quota`, `attach-import-draft-attestation`) + `requireVerifiedPeer` guard (returns `401` unless `s.scaleOutEnabled` and verified HMAC peer envelope).
- Unknown command returns `404`. Implemented commands in `pkg/api/owner_routing.go`:
  - `ping`: liveness, `controller_id`, `slot` (`nil` on standby), and coherent `role` (`primary`/`worker`/`standby`).
  - `mirror-wake`: wakes Standby/Worker live-state mirrors after state transitions.
  - `reserve-run-quota`, `release-run-quota`: Primary-fenced global & project concurrent run quota reservation/release (`WP3.2`).
  - `promotion-wake`: wakes pending test queue promotion on Primary slot `0`.
  - `stop-test`: slot-fenced stop/abort propagation across controller peers.
  - `execute-start-grant`, `grant-wake`, `void-refused-grant`: remote start-grant dispatch, worker grant-poll wake, and grant voiding (`WP3.2`).
  - `slot-inventory`, `drop-pool-targets`, `set-generator-drain-state`: per-slot generator inventory inspection, pool target eviction, and slot-scoped generator drain propagation (`WP3.4`).
  - `record-clock-observation`: Primary DB clock-skew sample collection across peers.
  - `report-scaleout-demand`, `sync-scale-state`: worker/standby scale-out demand signaling and immediate scale-state cache push (`WP4`).
  - `attach-import-draft-attestation`, `discard-import-draft-attestation`: Primary-hosted import draft attestation replication when shared KeyWrapper is unconfigured.
  - `list-browser-recordings`, `list-browser-storage-states`, `get-browser-storage-state`, `browser-recorder-install`, `get-browser-recorder-install`: Primary slot-0 fan-out discovery and Playwright runtime inspection across worker slots (`WP2.5`).
