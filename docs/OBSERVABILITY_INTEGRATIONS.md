# Observability Integrations

Configuration and operating guidance for Prometheus, OpenTelemetry, Dynatrace, Power BI, Elastic, and Confluence integrations.

## Retired monitoring integration

AppDynamics monitoring is retired and excluded from product builds. Existing connections, source selections, credentials and run evidence remain stored. Historical evidence is available through generic monitoring archive and export views. Remove retired sources from scenario/run bindings before launching a new test. See [retired integrations](RETIRED_INTEGRATIONS.md).

## Run-bound monitoring storage and signing

Enable supported run monitoring for exact project IDs in `APEXLOAD_RUN_MONITOR_PROJECTS`. Controller assignment signing requires a persistent base64-encoded 32-byte Ed25519 seed in `APEXLOAD_MONITOR_SIGNING_SEED`; assigned collectors use the corresponding base64 public key through `APEXLOAD_MONITOR_PUBLIC_KEY` or `--monitor-public-key`. Preserve this trust configuration across controller restarts.

HA controller replicas must share the database and durable monitoring artifacts. Object storage uses the configured archive backend. For filesystem artifacts, mount the same shared path on every replica and set `APEXLOAD_MONITOR_SHARED_FILESYSTEM=true` only after an administrator verifies the shared mount. This setting is an attestation and does not provision or validate storage. Supported provider readiness fails when HA filesystem artifacts are not attested as shared.


## Prometheus target-system test monitoring

Project administrators configure **Settings → Prometheus test monitoring** (`#/settings?setting=prometheus-capture`), verify the saved revision at its selected direct or collector location, and create `prometheus-query` sources in **Monitoring → Telemetry**. Typed PromQL queries retain approved labels, units, semantics, query identity, optional freshness companions and scoped target/alert summaries. Tests and scenarios select sources explicitly; preparation freezes revisions and acceptance rules without SUT traffic.

Live timelines, five-minute maximum delayed-data reconciliation, canonical archives, analysis and terminal criteria use the common durable provider pipeline. Missing required evidence remains Inconclusive and cannot pass CI. Existing APEX platform graphs, `/metrics`, imported dashboard behavior and the legacy collector `prometheus` pack remain separate. Explicit dashboard adoption resolves a reviewed disabled source draft without copying credentials or thresholds.

See [setup and operation](PROMETHEUS_MONITORING.md) and the archived specification (`docs/archive/plans/PROMETHEUS_MONITORING_SPEC_2026-10.md`). Real backend qualification follows fixture verification; no server version or Azure identity mode is certified solely by fixtures.

## Governed provider registry

Dynatrace, Elasticsearch, Prometheus query, Azure Log Analytics and Kubernetes event sources share the durable provider pipeline. Each one's contract is a descriptor in `pkg/monitorprovider/registry.go`, and the controller adds its ingestion, direct-collection, grant and submission hooks in `pkg/api/provider_monitoring.go`. Code dispatches through the registry; a test fails if any other Go source compares a provider name.

| Provider | Source pack | Scheduling | Observation | Default / minimum interval | Collector key |
| --- | --- | --- | --- | --- | --- |
| Dynatrace | `dynatrace` | Cursor: resumable queries under scan budgets | Interval buckets | 60 s / 60 s | Required |
| Prometheus query | `prometheus-query` | Polled at a fixed interval | Snapshot evaluations | 30 s / 15 s | Required when `auth_type` is `basic`, `bearer`, or `azure` (`service_principal`), or when `mtls: true` (unsealed only for `auth_type: none` or ambient Azure identity without mTLS) |
| Elasticsearch query | `elastic-query` | Windowed, re-reading a five-minute overlap | Interval buckets | 60 s / 30 s | Not used (controller only; native `elastic` collector sources require a collector key) |
| Azure Log Analytics | `azure-log-analytics` | Windowed, re-reading a five-minute overlap | Interval buckets | 60 s / 60 s | Not used (controller only) |
| Kubernetes events | `kubernetes` | Windowed, re-reading twelve minutes | Events (no metric points) | 60 s / 30 s | Not used (controller only) |

After load ends a source has five minutes to be reconciled, counted from when the controller finds the run over if that is later, as when the archives of its generators took long to collect. An Elasticsearch query or Azure Log Analytics source has its overlap and four minutes more when that is longer, nine minutes by default: its rows count as settled only once the overlap has passed and two reads agree.

Intervals may go up to 3,600 seconds. Dynatrace, Azure Log Analytics and Kubernetes default to direct execution. The registry marks Dynatrace and Elasticsearch query as trace-lookup providers: Dynatrace sources look up exemplar trace IDs, while Elasticsearch lookups run in the legacy ELK capture. An `elastic-query` search reserves room for a trace lookup but does not yet send exemplar trace IDs. Collectors must advertise the provider's capability (`elastic-query.v1`, `dynatrace.v1` or `prometheus-query.v1`); a job whose collector lacks it records that provider's `collector_*_contract_unavailable` coverage reason.

### Provider qualification

Each governed provider/pack has a record in `docs/qa/qualification/<provider>.json`
or a pack-specific `<provider>.<pack>.json` override. A legacy record applies
only to the pack it names. Each record uses `apexload.provider_qualification.v1`
and describes its required permissions, any real
environments it was checked against (product and API versions, non-production
tenant type, permissions, observed limits and date) and an outcome per
capability with its evidence. **Qualified** means checked against such an
environment; **fixture-tested** means exercised only against fixtures that
model the provider's documented contract, which does not establish
compatibility with a licensed tenant. A `docs/qa` test requires a record for
every provider in the registry, covering the capabilities the registry
declares, with evidence that names existing test functions, and keeps this
table in step with the records. Update a record when a
qualification succeeds, then regenerate the table with
`APEXLOAD_UPDATE_QUALIFICATION_TABLE=1 go test ./docs/qa -run TestQualificationTableMatchesRecords`.

<!-- provider-qualification:begin -->
| Provider | Capability | Status | Qualified on |
| --- | --- | --- | --- |
| Azure Log Analytics | metrics | fixture-tested | — |
| Dynatrace | metrics | fixture-tested | — |
| Dynatrace | diagnostics | fixture-tested | — |
| Dynatrace | grail queries | fixture-tested | — |
| Dynatrace | trace lookup | fixture-tested | — |
| Dynatrace | run header | fixture-tested | — |
| Dynatrace | deep links | fixture-tested | — |
| Dynatrace | load phase annotations | fixture-tested | — |
| Elasticsearch query | metrics | fixture-tested | — |
| Elasticsearch query | trace lookup | fixture-tested | — |
| Elasticsearch query | opensearch profile | fixture-tested | — |
| Elasticsearch query | deep links | fixture-tested | — |
| Elasticsearch query | legacy capture | fixture-tested | — |
| Elasticsearch (elastic) | metrics | fixture-tested | — |
| Elasticsearch (elastic) | diagnostics | fixture-tested | — |
| Elasticsearch (elastic) | trace lookup | fixture-tested | — |
| Elasticsearch (elastic) | run header | fixture-tested | — |
| Elasticsearch (elastic) | esql | fixture-tested | — |
| Elasticsearch (elastic) | pagination | fixture-tested | — |
| Elasticsearch (elastic) | private collector | fixture-tested | — |
| Elasticsearch (elastic) | component health | fixture-tested | — |
| IBM MQ | metrics | fixture-tested | — |
| Kubernetes events | metrics | unsupported | — |
| Kubernetes events | diagnostics | fixture-tested | — |
| OpenSearch (elastic) | metrics | fixture-tested | — |
| OpenSearch (elastic) | diagnostics | fixture-tested | — |
| OpenSearch (elastic) | trace lookup | fixture-tested | — |
| OpenSearch (elastic) | run header | fixture-tested | — |
| OpenSearch (elastic) | esql | unsupported | — |
| OpenSearch (elastic) | pagination | fixture-tested | — |
| OpenSearch (elastic) | private collector | fixture-tested | — |
| OpenSearch (elastic) | component health | fixture-tested | — |
| Prometheus | metrics | qualified | Prometheus 2.55.1 (2026-10-04); Prometheus 3.13.0 (2026-10-04) |
| Prometheus | diagnostics | qualified | Prometheus 2.55.1 (2026-10-04); Prometheus 3.13.0 (2026-10-04) |
| Prometheus | discovery | qualified | Prometheus 2.55.1 (2026-10-04); Prometheus 3.13.0 (2026-10-04) |
| Prometheus | private collector | fixture-tested | — |
| Prometheus | azure managed prometheus | fixture-tested | — |
| Prometheus | kubernetes presets | fixture-tested | — |
<!-- provider-qualification:end -->

### Bucketed Elasticsearch capture

See [Bucketed Elasticsearch capture](ELASTIC.md#bucketed-elasticsearch-capture) for the maintained contract and evidence.

## Confluence Data Center and Cloud result publishing

APEX Load supports both self-managed **Atlassian Confluence Data Center (8.5 LTS+)** and **Atlassian Confluence Cloud**:

- **System Administrator Governance** (`Settings → Integrations → Confluence` or `APEXLOAD_CONFLUENCE_*` environment variables): controls global enablement, allowed deployment modes (`data_center` / `cloud`), allowlisted Data Center hostnames, approved private VNet CIDR ranges (while keeping Azure IMDS `169.254.169.254`, Azure wireserver `168.63.129.16`, and loopback blocked), custom Root CA PEM bundles (`TLS >= 1.2`), public APEX Load base URL (`#/report/{testId}` backlinks), request timeout, and attachment size/HTML limits.
- **Confluence Data Center (8.5+)**: project administrators configure an HTTPS base URL (preserving optional context paths such as `/confluence`), **Personal Access Token (`Bearer`)** or **REST API Basic Auth (`username` + password secret reference)**, alphanumeric space key (e.g. `PERF`), and numeric parent page ID using Confluence REST API v1 (`/rest/api/content` and `/rest/api/content/{id}/child/attachment` with `X-Atlassian-Token: nocheck`).
- **Confluence Cloud**: project administrators configure an HTTPS Cloud site URL, Atlassian account email, numeric space and parent page IDs, and an API token secret reference using Confluence REST API v2 (`/wiki/api/v2/pages` and v1 attachment uploads; [Atlassian API reference](https://developer.atlassian.com/cloud/confluence/rest/v2/api-group-page/), [Atlassian authentication guide](https://developer.atlassian.com/cloud/confluence/basic-auth-for-rest-apis/)). When migrating from Data Center to Cloud, updating a destination's deployment type cleanly reconciles new pages under the Cloud parent while preserving historical run records.

Secret values are never saved in connection records or returned by the API. Save the connection, then use **Test saved connection** to verify parent-page access in the selected space.

Editors can publish from either the Run Report export dialog (`POST /api/v1/tests/{id}/publish/confluence`) or **Build a report** (`POST /api/v1/tests/{id}/report/publish/confluence`). Each run maintains one page per connection containing Storage Format XHTML tables, verdicts, optional inline PNG chart attachments (`<ac:image><ri:attachment ... /></ac:image>`), an optional self-contained Interactive Light HTML dashboard attachment (`include_light_html: true` when enabled by `allow_html_attachments`, linked via `<ac:link><ri:attachment ... /></ac:link>`), and a link to the full APEX Load report. Publishing again updates the page and its attachments in place. If a page creation response is uncertain, APEX Load reconciles by run title beneath the configured parent before creating another page.

Automatic publishing is off by default. A project administrator can enable it on one connection per project after setting `APEXLOAD_PUBLIC_URL` (or the Confluence governance public base URL) on the controller. Every finalized archived run in that project, including failed and aborted runs with an archive, is queued durably and retried up to three times without affecting the test outcome. Deleting a connection leaves existing Confluence pages and recorded page links in place.


## Prometheus scrape endpoint

APEX Load exposes platform Prometheus metrics from the controller at `GET /metrics`:

| Binary | Environment variable | Default | Listener behavior |
| --- | --- | --- | --- |
| `controller` | `APEXLOAD_ADDR` | `127.0.0.1:8080` (`:8080` in `production`/`prod`) | Serves `GET /metrics` alongside the REST API **only** when `APEXLOAD_METRICS_ADDR` is unset. |
| `controller` | `APEXLOAD_METRICS_ADDR` | unset | Dedicated scrape listener (for example `:9091` in production Kubernetes overlays); disables `/metrics` on `APEXLOAD_ADDR` so NetworkPolicy and `ServiceMonitor` rules can isolate scrape traffic. |
| `controller` | `APEXLOAD_METRICS_TOKEN` | unset | Requires `Authorization: Bearer <token>` on `GET /metrics` scrapes. |
| `controller` | `APEXLOAD_PROMETHEUS_URL` | unset | Configures the controller's Prometheus query client for dashboard graph overlays (separate from `/metrics`). |
| `controller`, `generator` | `APEXLOAD_PPROF_ADDR` | unset | Optional Go `net/http/pprof` listener (must bind a loopback IP in production). |
| `generator` | `APEXLOAD_GENERATOR_LISTEN_ADDR` / `APEXLOAD_GENERATOR_HEALTH_ADDR` | `:9090` / `:9092` | Generators do **not** expose an HTTP `/metrics` endpoint; they stream execution and capacity telemetry over gRPC to the controller (exported under `apexload_generator_*`, `apexload_scaling_*`, `apexload_capacity_*` and `apexload_telemetry_*` on the controller's `/metrics` endpoint) and serve unauthenticated gRPC readiness probes on `APEXLOAD_GENERATOR_HEALTH_ADDR`. |

The workstation collector agent has separate source-specific packs. `linux-hosts` reads Linux `/proc` host metrics, `go-runtime` reads the agent process, and `prometheus` scrapes an explicitly configured `-prometheus-url` (or `APEXLOAD_COLLECTOR_PROMETHEUS_URL`). The collector must be registered with each selected pack in its allow-list. The initial Prometheus pack accepts text exposition 0.0.4 with up to 512 finite, unlabeled numeric samples from a 1 MiB response. It preserves declared metric kinds and explicit millisecond timestamps; undeclared kinds remain unknown. Labeled and non-finite samples are counted as skipped and degrade the heartbeat. Duplicate samples and unsupported formats fail the scrape. Scrapes have a 10-second deadline and do not follow redirects; the URL cannot contain credentials, query parameters, or a fragment. An unavailable source degrades the heartbeat and is not reported under another pack name. The collector metrics API also returns a bounded `metric_points` projection with collector identity, source timestamps, and current freshness. `metric_points_coverage` counts returned, omitted, invalid, and source-skipped samples. Collector heartbeat snapshots are separate from test evidence. When a legacy scrape source is explicitly selected through run-monitor bindings, accepted typed point batches can be retained in the run archive; use `prometheus-query` for the project-governed labelled PromQL workflow.

The controller is scrape-only. Remote write is configured on the external Prometheus server; see `deployments/k8s/monitoring/prometheus-remote-write-example.yaml`.

### Controller

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `apexload_up` | gauge | none | Controller scrape health. |
| `apexload_websocket_clients` | gauge | none | Connected WebSocket clients. |
| `apexload_test_count` | gauge | none | Tests tracked in controller memory. |
| `apexload_tests_by_status` | gauge | `status` | Tests by lifecycle status. |
| `apexload_max_concurrent_tests` | gauge | none | Configured concurrent-test limit. |
| `apexload_metrics_interval_seconds` | gauge | none | Configured live metrics publish interval. |
| `apexload_notification_delivery_failures_total` | counter | none | Webhook deliveries that failed after retry. |

With HA execution leadership (`APEXLOAD_CONTROLLER_HA=true`) every replica also exports the execution lease, read from the lease store (one bounded read a second, shared with `/api/v1/system/execution-readiness`):

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `apexload_execution_leader` | gauge | none | 1 when this replica is the admitted execution leader. |
| `apexload_execution_lease_observed` | gauge | none | 1 when this replica could read the lease store; 0 when the read failed or timed out. The two metrics below are absent then, and also while no controller has ever held the lease (no lease row yet). |
| `apexload_execution_lease_generation` | gauge | none | The lease's generation (term), as the lease store records it. |
| `apexload_execution_lease_holder` | gauge | `holder`, `state`, `self` | Always 1. `holder` is the holding controller's identity (`APEXLOAD_CONTROLLER_ID`, or its host name and an instance ID), `state` is `held`, or `expired` while no controller holds it (the last holder is named), and `self` is `true` on the holder itself. |

### Scaling And Capacity

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `apexload_scaling_vusers` | gauge | `state` | Queued and active VUsers. |
| `apexload_scaling_tests` | gauge | `state` | Queued and active tests. |
| `apexload_scaling_protocol_vusers` | gauge | `state`, `protocol` | Queued and active VUsers by protocol. |
| `apexload_capacity_available_generators` | gauge | `scope` | Configured/effective/reserved/shared/live generator capacity. |
| `apexload_generator_region_count` | gauge | `region` | Configured generator inventory entries by region. |
| `apexload_generator_region_available_capacity` | gauge | `region` | Available VUser capacity by region. |
| `apexload_generator_region_active_vusers` | gauge | `region` | Active VUsers by region. |
| `apexload_generator_capacity_state_count` | gauge | `region`, `state` | Generator capacity states by region. |
| `apexload_generator_drain_state_count` | gauge | `region`, `state` | Generator drain states by region. |
| `apexload_generator_compatibility_state_count` | gauge | `region`, `state` | Generator compatibility states by region. |

### Telemetry Pipeline

These series are emitted only for non-terminal tests with live telemetry.

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `apexload_telemetry_dropped_results_total` | counter | `test_id` | Collector samples dropped by the engine. |
| `apexload_telemetry_shedded_arrivals_total` | counter | `test_id` | Open-workload arrivals shed by the engine. |
| `apexload_telemetry_dropped_subscriber_batches_total` | counter | `test_id` | Generator metrics batches dropped because stream subscribers were full. |
| `apexload_websocket_dropped_messages_total` | counter | `test_id` | WebSocket client messages dropped by the controller. |
| `apexload_websocket_dropped_events_total` | counter | `test_id` | WebSocket broadcast events dropped by the controller. |
| `apexload_telemetry_sample_age_ms` | gauge | `test_id` | Age of the latest telemetry sample. |
| `apexload_telemetry_generator_processing_lag_ms` | gauge | `test_id` | Generator-side collection-to-publish lag. |
| `apexload_telemetry_transport_lag_ms` | gauge | `test_id` | Generator-to-controller transport lag. |
| `apexload_telemetry_controller_fanout_lag_ms` | gauge | `test_id` | Controller-to-dashboard fan-out lag. |

### Messaging

Messaging metrics are emitted only for non-terminal tests whose dependency telemetry includes JMS, Kafka, or Event Hubs targets.

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `apexload_messaging_consumer_lag_ms` | gauge | `test_id`, `protocol`, `target` | Average consumer lag. |
| `apexload_messaging_consumer_offset_lag` | gauge | `test_id`, `protocol`, `target` | Average offset or sequence backlog. |
| `apexload_messaging_e2e_latency_ms` | gauge | `test_id`, `protocol`, `target` | Average producer-to-observed-consume latency. |
| `apexload_messaging_partition_skew_pct` | gauge | `test_id`, `protocol`, `target` | Produce skew across partitions. |
| `apexload_messaging_throttled_total` | gauge | `test_id`, `protocol`, `target` | Throttle, server-busy, and quota responses. |
| `apexload_messaging_dead_lettered_total` | gauge | `test_id`, `protocol`, `target` | Dead-lettered message count. |
| `apexload_messaging_messages_sent_per_sec` | gauge | `test_id`, `protocol`, `target` | Average send rate. |
| `apexload_messaging_messages_received_per_sec` | gauge | `test_id`, `protocol`, `target` | Average receive rate. |

### Troubleshooting

- If `apexload_up` is absent, verify the ServiceMonitor points at the `metrics` service port and that NetworkPolicy allows Prometheus to reach it.
- If telemetry lag or drops alert, compare `apexload_telemetry_*` series with dashboard telemetry-health banners and controller logs.
- `APEXLOAD_PPROF_ADDR` can expose unauthenticated Go pprof for CPU/memory investigation when enabled by the operator. Production startup rejects non-loopback pprof binds; use an explicit loopback address plus port forwarding.
- `APEXLOAD_PROMETHEUS_URL` configures the controller's Prometheus query client for dashboard graph overlays; it is separate from the `/metrics` scrape endpoint.


## OpenTelemetry tracing

Status: Current

APEX Load can export vendor-neutral OTLP traces from the standalone controller
and generator binaries. Export is strictly opt-in: the default process installs
no SDK provider, creates no exporter, and opens no collector connection. The
desktop application remains correlation-only so local operator activity is not
exported implicitly.

### Enable tracing

Set the following on both controller and generator processes:

```bash
APEXLOAD_OTEL_ENABLED=true
OTEL_EXPORTER_OTLP_ENDPOINT=https://otel-collector.example:4318
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_SERVICE_NAME=apexload-controller # use apexload-generator on generators
OTEL_TRACES_SAMPLER=parentbased_traceidratio
OTEL_TRACES_SAMPLER_ARG=0.10
APEXLOAD_OTEL_ACTION_SAMPLE_RATIO=0.01
```

`OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` and
`OTEL_EXPORTER_OTLP_TRACES_PROTOCOL` take precedence over their common OTLP
counterparts. `http/protobuf` and `grpc` are supported. The official exporters
also honor the standard trace-specific/common headers, TLS certificate, client
certificate/key, timeout, compression, `OTEL_RESOURCE_ATTRIBUTES`, and
`OTEL_SERVICE_NAME` variables. Put authentication in
`OTEL_EXPORTER_OTLP_HEADERS`; endpoint URLs containing credentials or query
strings are rejected.

For Helm installs, set `tracing.enabled`, `tracing.endpoint`, and the sampling
values in the release configuration. If the collector requires headers, put
the complete `OTEL_EXPORTER_OTLP_HEADERS` value in an existing Kubernetes
Secret and set `tracing.headersSecretName` plus, when needed,
`tracing.headersSecretKey`. The chart injects the Secret key into both
controller and generator processes without copying the credential into the
release values or ConfigMap.

An enabled process fails startup when its endpoint, protocol, sampler, or ratio
is invalid. Export uses the SDK batch processor and shutdown is given a bounded
flush window. Integration-profile status is `configured` only after the SDK and
exporter initialize; this is startup readiness, not a live collector health
probe.

### Span coverage

- inbound controller HTTP requests, named by method and matched route pattern;
- test-start orchestration and complete local test execution;
- distributed test launch orchestration through generator commit (the durable
  terminal state remains the source of truth for distributed completion);
- sampled protocol action execution, including retry count and safe outcome;
- controller/client and generator/server unary and streaming gRPC boundaries;
- generator engine work linked to the detached `CommitWork` server context; and
- W3C context injection into HTTP protocol requests when script traceparent
  propagation is enabled.

Action span names are static (`apexload.action`). Attributes contain durable
test/project/scenario identifiers, controlled action-type/protocol values,
counts, and outcomes. Free-form test, action, and group names plus user-supplied
script IDs are excluded. Identifier length limits are defense in depth, not
redaction: operators should still treat exported identifiers as telemetry.
Targets, URLs, query strings, request/response bodies, headers, raw error
messages, and arbitrary baggage are not exported. Explicit script `traceparent`
headers remain authoritative; setting `traceparent: false` continues to
suppress automatic context injection.

The test-run sampler follows standard `OTEL_TRACES_SAMPLER` semantics. Its
default is `parentbased_traceidratio` at `0.10`. High-volume action spans have a
second deterministic sampler controlled by
`APEXLOAD_OTEL_ACTION_SAMPLE_RATIO` (default `0.01`); skipped actions retain the
active parent context, so HTTP propagation remains continuous without exporting
every action.

### Run-level trace context

A run can opt into correlation headers for operator-approved origins with the
`trace_context` run setting (Run setup → Trace context, or `trace_context` on
`POST /api/v1/tests`): `{"enabled": true, "transaction_marker": true,
"origins": ["https://shop.example.com"]}`. Origins are `scheme://host[:port]`
only, at most 32, shared with supported provider run-header origins bound to the
run.

- `enabled` sends generated `traceparent` headers to the approved origins,
  even when an imported script persisted `traceparent: false`, and strips
  generated context on every other hop, including redirects. Each top-level
  source transaction instance gets its own trace (actions outside a
  transaction get one each; nested transactions, `http_sequence` children and
  concurrent groups share the enclosing trace), and every request gets its own
  span ID. This works with OTel export off. With export on, a transaction root
  is exported only when `APEXLOAD_OTEL_ACTION_SAMPLE_RATIO` admits it, linked
  to the run span rather than parented by it.
- `transaction_marker` adds `X-Dynatrace-Test: VU=…;SI=APEXLoad;TSN=…;LSN=…;LTN=…`
  with the VUser number and bounded transaction, script and test names. It
  never carries parameter values.
- Script-authored `traceparent` and `X-Dynatrace-Test` headers are never
  changed or stripped.

Distributed runs that use either option require generators advertising
`correlation_policy_v2`; older generators fail before any traffic starts. Runs
without the setting behave as before.

Archive rows record the context each request actually sent: `trace_sent`,
`trace_source` (`authored`, `propagated` or `generated`), `sent_trace_id` and
`sent_span_id`. `trace_id` and `span_id` come from that context, so a gateway's
`X-Request-Id` no longer replaces them. `trace_sent` means a send was
attempted: a fresh HTTP cache hit, a request whose connection failed before
any headers were written, a message rejected before reaching its client and a
Kafka record still buffered in an open transaction all archive
`trace_sent: false` with no `trace_id`. Rows written before this change, or by
protocols that do not record it, omit `trace_sent`.

These behaviours are covered by unit and engine tests against local HTTP
servers; they have not yet been qualified against a live APM tenant. What sending
the context costs the generator is [measured by a script](PERFORMANCE_BENCHMARKS.md#tracing-overhead);
no result and no limit are recorded yet.

### Trace exemplars and provider lookups

Only requests whose trace context was actually sent (`trace_sent: true` with a
valid trace ID) become exemplars.

- **Live:** each transaction keeps, per metrics window, its slowest success,
  its first error and one uniformly sampled request, carried as `exemplars`
  (trace ID, span ID, duration, success, status, reason) on live transaction
  metrics. Generators advertise `exemplars_v1`; the controller falls back to
  correlation IDs for generators without it.
- **Provider lookups:** ELK, Dynatrace log capture and native Dynatrace trace
  attribution no longer stop at the first 64 trace IDs of the run. Each poll
  takes the best 64 exemplars since its previous poll: errors first, then slow
  requests, then representative samples. ELK and Dynatrace log capture only
  filter by trace ID when no test ID field is configured, so only those polls
  record lookups. Native Dynatrace still proves at most 64 trace IDs per job;
  they are now the run's errors and slowest requests rather than its first.
- **Lookup outcomes:** each looked-up trace ID is archived in
  `provider_lookups.jsonl` (`apexload.provider_lookup.v1`) as `found`,
  `not_found` or `error`. `result_limited` marks a miss when the provider
  returned its row limit (20 for ELK, 100 for Dynatrace logs), so the miss is
  not conclusive. `not_sampled`, `not_retained` and `expired` are reserved for
  when providers report sampling and retention. At most 20,000 outcomes are
  kept (`provider_lookups_truncated`). Distributed runs keep them with the
  controller's capture state, like the capture evidence.
- **Post-run exemplars:** after finalization, `exemplars.jsonl`
  (`apexload.exemplar.v1`) holds, per transaction (population, group and
  name) and interval, up to two slowest successes, two errors of distinct
  error classes and two requests nearest the interval median. The median
  comes from `interval_distributions.jsonl`. Caps are 2,000 per transaction
  and 20,000 per run, taken round-robin across intervals and then across
  transactions so a cap thins the whole run instead of dropping its end.
  Ties break by duration, then timestamp, then trace ID. Selection is a pure
  function of the archive, so it is byte-identical when repeated.
  `exemplars_truncated` marks any cap.

### Timing provenance and clock observations

Metric points may carry an optional `timing` block (additive within
`apexload.metric_point.v1`): `clock_source` (`generator`, `collector`,
`provider` or `controller`), `offset_status` (`measured` or `unknown`),
`clock_offset_ms` (the source's clock minus the controller's) and
`clock_uncertainty_ms`, plus `resolution_seconds`, `freshness_seconds` and
`received_at` where they apply. Offsets are evidence for ordering, never a
silent correction: a point more than 30 s ahead of its receipt keeps its
`clock_skewed` quality.

- **Collectors** time each heartbeat. The controller stamps its replies with
  `X-Apex-Clock-Received` and `X-Apex-Clock-Sent` (Unix nanoseconds), and the
  agent derives its offset, round trip and uncertainty (half the round trip)
  from the four timestamps. Points it timed itself for a run carry that
  measurement, stamped once so a retried batch keeps its identity; without a
  measurement in the last five minutes they say `unknown`. Adapter points
  (CloudWatch, Azure Monitor, OTLP) and samples that bring their own
  timestamp were timed by another clock and carry no collector timing. Older controllers
  send no stamps and older agents send no timing; both keep working.
- **Generators** are re-measured every 30 seconds while a distributed run is
  live (`APEXLOAD_CLOCK_PROBE_INTERVAL`, a Go duration, can only lengthen
  that; 30 s is the minimum), by the same heartbeat exchange the start barrier uses,
  including after HA adoption.
- **Providers** (Dynatrace, Prometheus queries, Elasticsearch
  query buckets) never exchange clocks with the controller, so their points say
  `unknown` with an uncertainty of half the bucket or evaluation step;
  Prometheus points add `freshness_seconds` when the sample time is known. The
  timing depends only on the point, so re-reading a bucket persists identical
  content.

Measured offsets are archived after finalization in `clock_observations.jsonl`
(`apexload.clock_observation.v1`): source, clock source, observed time, offset,
round trip and uncertainty, at most one per source per 30 seconds and 10,000
per run (`clock_observations_truncated`). Windows only move forward: after the
controller's wall clock steps back, a source's observations are not recorded
until the clock passes its last recorded window, and that gap is not marked
truncated. The file is written only when the run measured a clock.
A generator's offset is against the clock it stamps its pongs and telemetry
with: its wall clock, advanced on its monotonic clock from an anchor that is
moved to the wall clock only at a heartbeat answered while it has no test
assigned, and only when the two have drifted more than 1 second apart. A
wall-clock step on the generator during a run therefore moves neither its
telemetry nor these offsets; a step of more than 1 second shows at the
first probe after the run, and a smaller one (an ntpd step of 600 ms, say)
never moves the anchor, so the offsets can stay up to 1 second away from
the generator's wall clock while their uncertainty says a few
milliseconds. Such a step does move the run's transaction timestamps,
which these offsets do not track. Observations live with the controller holding the run, so a
collector batch accepted by another replica, or a probe lost to a controller
restart, is not archived. With HA, offsets are against the replica that
measured them: generator observations name the execution owner in
`controller`, but a collector's offset is against whichever replica answered
its heartbeat. The uncertainty does not include skew between replicas, so keep
controller replicas NTP-synchronized.

A generator's current offset also qualifies the telemetry stages measured
across its clock and the controller's. Its transport lag is corrected by the
offset and its oldest sample's collection time mapped to the controller's
clock before the sample age is taken; `telemetry.transport_lag_quality` and
`telemetry.sample_age_quality` then say `qualified` with the uncertainty.
Without a current calibration the stages stay as measured and say why:
`uncalibrated`, `calibration_expired` (three probe intervals passed on the
controller's monotonic clock), `clock_jump` (an offset that moved more than
twice its uncertainty, until a consistent probe confirms it) or `clock_step`
(the controller's wall clock stepped by more than 100 ms, detected between
probes, at every receipt since the last probe, and between a stored batch's
receipt and its publication); an unqualified negative duration, or a
corrected one below zero by more than its uncertainty (`implausible`), is
unavailable. Probes run every 30 seconds; `APEXLOAD_CLOCK_PROBE_INTERVAL` can
only lengthen that.

Fleet figures take the worst quality of the contributing generators. The
oldest sample is the earliest on the controller's clock (each qualified
generator's collection time corrected by its own offset), and
`lower_bound_ms` on a quality is the largest value the qualified generators
prove (corrected value minus uncertainty), so a definite breach on one
generator is still scored when another is unqualified or less certain. A
budget decision on an unqualified stage with no such proof, or on a qualified
one whose uncertainty straddles the budget, is listed under the diagnostic's
`unscored` and is never a breach: with no breach the run health status is
`unscored` (its `unscored` list says which stages and why), coverage counts
the interval as unknown and the archive telemetry summary counts it under
`unscored_intervals` and reports `unscored` rather than `healthy`. The
dashboard's own clock is not exchanged yet, so browser-side age is not
qualified.

### Deep links

Archived exemplars carry links that open their trace in the run's providers:
`GET /api/v1/tests/{id}/archive/exemplars` (viewer; `limit` up to 1000,
`offset`, and optional `group`, transaction `name`, `population` and an
inclusive RFC 3339 `from`/`to` window) returns each exemplar with
`links`, one per trace-capable connection the run used: its legacy ELK and
Dynatrace captures and its trace-lookup monitor sources (Dynatrace and
Elasticsearch query). `total` counts the matching exemplars across pages;
`capture_truncated` means the archive kept fewer exemplars than the run
selected. When link settings cannot be read, exemplars are still returned,
without links and with `links_unavailable`.

- **Templates.** Each Dynatrace or ELK connection can hold a trace link
  template, saved with `PUT /api/v1/projects/{id}/monitoring/connection-links/{kind}/{connection_id}`
  (`kind` is `dynatrace` or `elk`; project admins, with `GET` for editors) as a
  revisioned definition. Templates may use only `{trace_id}`, `{entity_id}`,
  `{from_utc}` and `{to_utc}` (RFC 3339 UTC seconds). Validation requires
  HTTPS and one of the connection's own hosts, and an ELK connection may add
  a Kibana `ui_url` host because Kibana is not the search endpoint. Scheme and
  host must be literal. Trace and entity IDs must be plain identifiers (RFC
  3986 unreserved characters, not only dots), and every value is
  percent-encoded, so a value can never add a path, parameter, fragment or
  host, or change Kibana's state after it decodes the link. Save validates
  the template in effect, including a default built from `ui_url`, and a
  refusal names the template at fault. `problem` says why a saved template no
  longer fits, as after the connection's address changed; reports have no such
  links until it is fixed.
- **Defaults.** Dynatrace links open the distributed-tracing app on the
  platform (or environment) URL with `traceId`; they carry no timeframe, so
  for traces older than the app's default window, save a template with your
  tenant's timeframe parameter. ELK links open Kibana Discover around the
  exemplar's time once `ui_url` names Kibana, querying the connection's trace
  ID field when it has a plain name (free text otherwise); Discover opens on
  Kibana's default data view, so save a template naming the data view when
  that is not the logs index. With no Kibana URL there is no ELK link.
  Historical AppDynamics snapshot and current Dynatrace problem links remain on
  `ProviderDiagnostic.DeepLink`, validated against their connection's origin;
  Dynatrace ingestion applies the template target check.
- **Window templates.** A connection can also hold a `window_template` that
  opens a time window, not a trace: it may use only `{from_utc}` and
  `{to_utc}` (a run window names no trace or entity, so `{trace_id}` and
  `{entity_id}` are refused) and is validated like a trace template. ELK
  connections with a Kibana `ui_url` default to Discover over the window, the
  trace default without its query;
  Dynatrace connections have no default until a template is saved (use your
  tenant's timeframe parameters). `GET /api/v1/tests/{id}/archive/root-cause/links?from=&to=`
  (viewer) compiles them for one window of the run; the root-cause
  investigation offers them as "Open this window in …". Project
  administrators edit the trace, window and entity templates, and an ELK
  connection's Kibana URL, under **Link templates** of the connection in
  Settings › Test Capture & Publishing, or through the API.
- **Entity templates.** An `entity_template` opens one monitored entity. It must use
  `{entity_id}`, may use `{from_utc}` and `{to_utc}`, and refuses `{trace_id}`; it is
  validated like the others and has no default. An analysis's response offers it
  among a hypothesis's next steps for the entities its evidence measured, beside
  the window link, when the run used one connection of that provider.
- **Settings that no longer fit.** Saved settings are checked again whenever links
  are made, so a template that no longer fits its connection, for example after the
  connection's address changed, gives none. The connection's other templates still
  make theirs. An analysis's response names each such setting of the run's connections,
  with the reason, in `link_problems`, and the panel says which links are missing.
- **Budget.** Link settings are one definition per connection and do not count
  toward the project's 1000 mappings and comparisons. They outlive a deleted
  connection unused, since connection IDs are never reused.
- **Not yet.** Grafana Explore links need a Grafana or Tempo connection, which
  APEX Load does not have; Grafana is currently an annotation sink only.

### Provider breadth

- **OpenSearch** collects through the `elastic-query` source's `opensearch`
  profile (see Bucketed Elasticsearch capture).
- **Kubernetes restarts, OOM kills and scaling** come from Prometheus query
  presets: pod restarts and Deployment and HorizontalPodAutoscaler replicas
  from kube-state-metrics, and OOM kills from the kubelet's cAdvisor
  `container_oom_events_total` (see [Prometheus monitoring](PROMETHEUS_MONITORING.md)).
- **Kubernetes events** (evictions, node conditions, scheduling, rollouts) come
  from the `kubernetes` source (see Kubernetes events below).
- **Azure Log Analytics** counts and statistics come from the
  `azure-log-analytics` source (see Azure Log Analytics below).
- **IBM MQ** queue depth, maximum depth and oldest message age come from the
  collector's `ibmmq-queues` management pack (see IBM MQ queues below).

### Collector specifications

Each reader below was specified before it was written. None has been run against
a live system by this project unless its qualification record says so.

#### Broker state as root-cause series

- **Purpose.** Every archived management poll (Kafka offsets, Service Bus
  runtime, Solace SEMP, IBM MQ queues) is evidence for root-cause analysis, not only a
  monitoring view.
- **Source.** The run archive's `monitor_management` file. Nothing is collected
  again and no broker is contacted; the monitor points that repeat a snapshot
  are skipped so that a measure is not judged twice.
- **Series.** `depth`, `lag`, `dead_letter`, `transfer_dead_letter` and
  `oldest_age_ms` (IBM MQ, where queue monitoring is on), one per entity, connected to a dependency only by its exact name. A failed or stale
  poll is a gap, never a zero.
- **Not series.** Sizes in bytes, scheduled and transfer counts, and raw offsets
  stay in the snapshot: none says by itself that messages wait or are lost.
- **Bounds.** 128 entities, the run's own first, and what the series budget
  leaves (`management_series_truncated`).
- A new management kind must be read here in the change that adds it.
  [Root cause analysis](ROOT_CAUSE_ANALYSIS.md) describes how each is judged.

#### Post-analysis enrichment

- **Purpose.** An analysis knows when something changed; live monitoring had to
  ask before anyone knew. Once the first analysis is complete, the run's sources
  are asked what they recorded about those times.
- **Scope.** The source, connection and selectors the run froze, and nothing
  wider. The connection must still exist, be enabled and be at the revision the
  run used. Requests go through the provider's own governed client, with its
  address checks, rate limits, quotas and project secrets.
- **Asked.** Dynatrace problems, events and classic entities, and Kubernetes
  events: those written or repeated after the last poll that could see them, and
  those of polls that failed. Prometheus is not
  asked: its alerts and targets are current state only. Elasticsearch is not:
  logs found only where a change was looked for would look like a rise there.
  Grail and Smartscape are not: they are charged by what they scan. Log
  Analytics sources hold metrics only, and IBM MQ is reached by collectors only.
- **Bounds.** Five windows padded by two minutes, 20 requests, 60 seconds, 500
  diagnostics, 400 entities, 1 MiB. A token exchange is not counted. Clusters
  take at most ten of the requests together.
- **Storage.** The answers are scrubbed as collected evidence is and kept in the
  run's root-cause evidence revision, deleted with the run. The bundle carries
  which sources were asked, not the records.
- **Failure.** Recorded as a limitation of the second analysis. The first is
  never delayed or changed.

#### Kubernetes events

- **Purpose.** Say that a cluster evicted a pod, lost a node, could not schedule
  or rolled something out while the run went on, and when. Counts of these come
  from Prometheus presets; an event has the exact time and object.
- **Transport.** The controller lists core/v1 `events` of each named namespace
  over HTTPS with `pkg/kubeops`; there is no client library, watch or collector.
- **Address and trust.** `connection_id` is a cluster connection a system
  administrator registered for the platform, which gives the API server's address and CA. The
  addresses it may resolve to are checked at each connection: link-local (cloud
  metadata), multicast and, in production, loopback are refused. TLS is always
  verified. The controller's own in-cluster connection has no address to read:
  register that cluster by its address instead. The registration is read at each
  poll, so a corrected address or renewed CA takes effect during a run.
- **Credential.** `kubernetes.token_secret_name` names a project secret that
  holds a service-account token. The registered cluster's own credential can
  change workloads and is never used for a source. The token needs only this in
  each namespace:

  ```yaml
  rules:
    - apiGroups: [""]
      resources: ["events"]
      verbs: ["list"]
  ```

- **Scope.** 1-20 namespaces by name, with no wildcard. Events of cluster nodes
  are recorded in the `default` namespace: name it to read them.
- **Kept.** These reasons only; every other event is dropped where it is read:

  | Type | Reasons | Evidence of |
  | --- | --- | --- |
  | Eviction | `Evicted`, `Preempted`, `TaintManagerEviction` | `eviction` |
  | Node condition | `NodeNotReady`, `NodeNotSchedulable`, `NodeHasInsufficientMemory`, `NodeHasDiskPressure`, `NodeHasInsufficientPID`, `EvictionThresholdMet`, `Rebooted` | `node_condition` |
  | Out of memory | `OOMKilling`, `SystemOOM` | a provider event |
  | Scheduling | `FailedScheduling` | a provider event |
  | Rollout | `ScalingReplicaSet`, `DeploymentRollback` | `deploy_event` |
  | Scaling | `ScalingReplicaSet`, `SuccessfulRescale`, `TriggeredScaleUp` | a provider event |

  `ScalingReplicaSet` is a rollout when two replica sets of one Deployment were
  scaled within ten minutes, and scaling otherwise; events of the last twelve
  minutes are read again, so the first event of a slow rollout is corrected. A rollout of a StatefulSet
  or DaemonSet has no event that says so. Nor has a container killed at its own
  memory limit: use the Prometheus OOM kills preset for those.
- **Archived.** The reason, the type, the object's kind, namespace and name, a
  pod's node, and the time. Never the message, which is any text a controller
  wrote; it is read only to tell a rollout from scaling. An event object counts
  its repeats, so its first time and the latest at each poll are known.
- **Bounds.** 500 events per source and run (repeats of an event seen before
  are kept only while there are fewer than 250), ten pages of 500 per namespace and
  poll, 30 seconds per poll, 8 MiB per response. Past them coverage is
  `truncated`, the source ends incomplete and the analysis says its counts are
  lower bounds. A namespace the token may not read is `unavailable` by itself.
- **Retention.** A cluster keeps events for an hour by default. Poll at least
  that often.
- **After an analysis.** Post-analysis enrichment lists each namespace once
  more, for all the times it asks about, and keeps the events of those times by
  the same rules. The API has no filter by time and does not say how far back it
  goes: a time more than an hour ago is `enrichment_partial` unless the cluster
  still holds an event as old. A registration changed after the run ended is not
  used, because it may name another cluster. A namespace that cannot be read
  leaves the others' events. Reading ends at a cluster that cannot be reached,
  at the second namespace that times out, and when the requests or the time are
  used up; the reason then says how many namespaces were not read in full, and
  nothing is said about how far back the cluster's events go.
- **Qualification.** Fixture-tested only (`docs/qa/qualification/kubernetes.json`).

A source is created through the API; the dashboard has no form for it:

```json
{"pack": "kubernetes", "name": "Shop cluster events", "enabled": true, "connection_id": "<registered cluster>",
 "kubernetes": {"namespaces": ["shop", "default"], "token_secret_name": "shop-events-token"}}
```

#### Azure Log Analytics

- **Purpose.** Bucketed counts and statistics of log rows (exceptions, slow
  requests, throttled calls) beside the load, for services whose signals are in
  a Log Analytics workspace and not in Azure Monitor metrics.
- **Transport.** One `POST /v1/workspaces/<id>/query` per query to
  `https://api.loganalytics.io`, from the controller. Only that host and
  `login.microsoftonline.com` are contacted, at public addresses, and no redirect
  is followed. Sovereign clouds and Private Link are not supported.
- **Credential.** The project's own Entra application: `tenant_id`, `client_id`
  and the name of the project secret with its client secret. It needs **Log
  Analytics Reader** on the workspace. The controller's own managed or workload
  identity is not offered, because any project could then read whatever that
  identity can. The collector's `azure-monitor` pack does use such an identity,
  approved on the collector's host; it is not used here because a collector's
  points cannot be revised, and log rows arrive minutes late.
- **Queries.** At most eight, each a table, up to eight filters, and `count` or
  the `sum`, `avg`, `min`, `max` or `p95` of one numeric column. The controller
  writes the KQL from these; no query text is accepted, so a source cannot
  return a row's text, join another workspace or run a command. Every query
  ends in one number per bucket.
- **Buckets.** 60 seconds or more, whole ones only: the bucket the run starts or
  ends in is left out. No rows is a count of 0, and nothing for a statistic. The
  last five minutes (`overlap_seconds`) are read again at each poll, and after
  the load ends until they have settled, so late rows correct their bucket.
- **Bounds.** 120 buckets per poll, 45 seconds per poll, 1 MiB per response.
- **Failure.** A query that is refused, throttled or answered in part is
  `unavailable` by itself, with the HTTP status and not the server's text. It is
  read again from where it failed while that is within one poll's buckets, and
  after that its missed buckets stay missing (a coverage warning).
- **Root cause.** The series are interval gauges named by the query. A query's
  name says what it measures only through its words; record an
  `rca_metric_kind` decision where they do not.
- **Cost.** Each poll scans the tables' last five minutes at least. On Basic and
  Auxiliary tables that is charged by volume.
- **Qualification.** Fixture-tested only
  (`docs/qa/qualification/azure-log-analytics.json`).

A source is created through the API; the dashboard has no form for it:

```json
{"pack": "azure-log-analytics", "name": "Shop logs", "enabled": true,
 "log_analytics": {"workspace_id": "<GUID>", "tenant_id": "<GUID>", "client_id": "<GUID>", "client_secret_name": "shop-logs-secret",
  "queries": [
   {"name": "shop.exceptions", "table": "AppExceptions", "statistic": "count", "filters": [{"column": "AppRoleName", "operator": "==", "value": "checkout"}]},
   {"name": "shop.request_ms", "table": "AppRequests", "statistic": "p95", "column": "DurationMs", "unit": "ms"}]}}
```

#### IBM MQ queues

- **Purpose.** A queue that fills or that nobody reads is a cause the run's own
  clients cannot see.
- **Transport.** The administrative REST API of an mqweb server (IBM MQ 9.1.5 or
  later, `/ibmmq/rest/v2`), over HTTPS. PCF was not used: it needs IBM's C client
  in the collector. Two commands per queue and poll, both `DISPLAY`: `QLOCAL`
  for `CURDEPTH` and `MAXDEPTH`, and `QSTATUS` for `MSGAGE`. Nothing else can be
  sent.
- **Where.** The collector, on the management pipeline of Kafka, Service Bus and
  Solace: one approved origin at one fixed address, a pinned CA, no DNS, proxy,
  redirect or cookie, and one connection per poll.
- **Credential.** Basic, sealed to the collector for each poll and bound to the
  approved principal. The mqweb role **MQWebAdminRO**, which may only
  display, is enough. With **MQWebUser** instead, commands run as the principal
  itself, which then needs display authority on the queue manager and queues.
- **Scope.** 1 to 100 local queues named exactly. A generic name is refused.
- **Values.** `depth`, `max_depth`, `oldest_message_age_seconds`. The queue
  manager knows the age only while queue monitoring (`MONQ`) is on for the queue;
  otherwise it is `unsupported`, never 0.
- **Bounds.** 30 seconds or more between polls, 64 KiB per answer. A poll that
  runs out of time marks the rest `budget`, and the next one starts at another
  queue.
- **Failure.** An unknown or forbidden queue is unavailable by itself. A refused
  sign-in or an unreachable server ends the poll, so a wrong password is tried
  once per poll and not once per queue. A queue manager that is unknown or
  stopped costs only its own queues. A queue whose status could not be read keeps
  its depth, without an age, and the poll counts as incomplete.
- **Root cause.** `depth` with `max_depth` as its declared bound, and
  `oldest_age_ms`. Where a depth supports `broker_backlog` and was at 90% of the
  bound or more, the hypothesis says so: a full queue refuses more messages.
- **Qualification.** Fixture-tested only, against an HTTPS server that this
  project wrote from IBM's description of the API. No queue manager was used, so
  the exact form of the answers is not verified
  (`docs/qa/qualification/ibm-mq.json`).
- **Not built.** The dashboard has no form for this source; it is created through
  the API or CLI. Remote, alias and z/OS shared queues are not read.

[Monitoring and preparation](MONITORING_AND_PREPARATION.md#ibm-mq-management-source-configuration)
has the configuration.

### Messaging trace carriers

Messaging scripts opt in per script with `config.observability.trace_carrier:
"w3c"` (default `none`). Kafka, JMS on Solace, IBM MQ and Service Bus, and
Event Hubs then write the carrier their consumers' instrumentation reads.

| Protocol | Carrier |
| --- | --- |
| Kafka | `traceparent` and `tracestate` record headers |
| JMS (Solace, IBM MQ) | `traceparent` and `tracestate` message properties |
| Service Bus | Those properties plus `Diagnostic-Id` for Azure SDK consumers |
| Event Hubs | `traceparent`, `tracestate` and `Diagnostic-Id` event properties |

- **Producers:** each message carries a child of the transaction root (or of
  the active span) with its own span ID and the parent's flags and state.
  Without a root it starts a new unsampled trace. A `traceparent` or
  `Diagnostic-Id` the script sets wins and is recorded as authored. The
  producer row archives what was sent like an HTTP request (`trace_sent`,
  `sent_trace_id`), so producers can be exemplars.
- **Batches:** each Event Hubs batch member gets its own span, and the
  producer row links every member (`batch_member`).
- **Consumers:** a consumed message is not a child of the consumer's trace.
  The consumer row archives `trace_links` naming the producer's context,
  `consumed` or, for a redelivery, `redelivery` with the broker's delivery
  count when reported (JMS rollbacks and delivery counts, Kafka and Event
  Hubs duplicate offsets or sequence numbers). Earlier deliveries have no
  span of their own to link, so a redelivery links the producer context.
  Rows keep at most eight links (`trace_links_truncated`).

Distributed runs whose scripts opt in require generators advertising
`messaging_trace_carrier_v1`; older generators fail before any traffic starts.
These behaviours are covered by the protocols' in-memory brokers; they have
not yet been qualified against live brokers or APM tenants.

### Signal boundary

This implementation exports traces only. Prometheus remains the metrics
surface, structured process logs remain the logging surface, archived result
telemetry remains in APEX Load storage, and Dynatrace lifecycle notifications
remain event webhooks. Native OpenTelemetry metrics/log export is not currently
implemented.


## Power BI publishing workflow

APEX Load can publish a completed run's results to a Microsoft Power BI **push dataset** so release managers and executives can track performance trends in the BI platform they already use. Publishing is **manual and per-run**: an editor opens a completed run's report page and clicks **Publish to Power BI**.

What gets published:

- one **run summary row** per run (verdict, SLA rollup, throughput, percentiles), and
- one **transaction row** per action and per group (stats + per-transaction SLA outcome).

Full time-series data is *not* pushed; the run row carries a deep link (`apexload_url`) back to the APEX Load report for engineers who need per-interval detail.

### Prerequisites (platform team)

1. **Azure AD app registration** (service principal) with a client secret.
2. Power BI tenant setting **“Allow service principals to use Power BI APIs”** enabled (Admin portal → Tenant settings → Developer settings), scoped to a security group containing the principal.
3. The service principal added as **Member** (or Admin) of the target Power BI **workspace**.
4. No API permissions/consent are required beyond workspace membership for push-dataset calls; the token is requested with the `https://analysis.windows.net/powerbi/api/.default` scope.

### APEX Load configuration (system admin)

Settings → **Power BI** (`#/settings?setting=powerbi`):

| Field | Notes |
|---|---|
| Enabled | Gates the publish action on run reports. |
| Azure AD tenant ID | Directory (tenant) GUID. |
| Client ID | Application (client) ID of the service principal. |
| Client secret environment variable | Name of a controller env var (e.g. `APEXLOAD_POWERBI_CLIENT_SECRET`) holding the secret. The secret value is never stored or returned by the API. |
| Workspace ID | GUID of the workspace (from its URL). |
| Dataset name | Default `APEX Load Performance Runs`. Created automatically on first publish. |
| Authority URL / API base URL | Defaults target the public cloud (`https://login.microsoftonline.com`, `https://api.powerbi.com/v1.0/myorg`). Point these at sovereign or internal endpoints when applicable — both hosts are added to the outbound allow-list and may resolve to private address space; all other egress remains SSRF-guarded. HTTPS is required in production (`APEXLOAD_POWERBI_ALLOW_INSECURE_HTTP=true` is the explicit lab-only escape hatch). |
| Dashboard base URL (optional) | Absolute base for the `apexload_url` deep links pushed into the dataset (e.g. `https://apexload.example.com`). Recommended: when unset, links fall back to the publish request's own host (strictly validated), which may be wrong behind path-rewriting proxies. |

Use **Test connection** after saving to verify token acquisition and workspace access.

### Dataset schema (v2)

Two tables, related on `run_id` (relationship is created with the dataset, cross-filtering both directions). Version 2 added the HTTP version mix columns and version 3 the metric SLA columns; a dataset created by an earlier build reports drift until it is recreated (see below).

#### `runs` — one row per published run

| Column | Type | Source |
|---|---|---|
| `run_id` | String | Test ID |
| `publish_id` | String | Unique per publish; use for dedupe |
| `test_name` | String | |
| `project_id`, `release_id`, `application_id` | String | Run provenance |
| `status` | String | Final run status (COMPLETED/FAILED/…) |
| `verdict` | String | Report verdict (Pass / Conditional Pass / Fail) |
| `started_at`, `completed_at` | DateTime | Run wall-clock bounds |
| `duration_seconds` | Double | |
| `avg_tps` | Double | total transactions / duration |
| `total_vusers`, `peak_active_vusers` | Int64 | |
| `total_transactions`, `total_errors` | Int64 | |
| `error_pct` | Double | |
| `avg_ms`, `min_ms`, `max_ms` | Double | Response times |
| `p50_ms`, `p90_ms`, `p95_ms`, `p99_ms` | Double | Percentiles |
| `peak_tps`, `peak_target_tps` | Double | |
| `sla_evaluated`, `sla_passed`, `sla_warned`, `sla_failed` | Int64 | SLA rollup counts |
| `metric_sla_evaluated`, `metric_sla_failed` | Int64 | Metric SLAs (route latency and monitored metrics) judged pass, fail or warning, and those that failed. Provider-pinned monitoring rules are included; not-evaluated and not-applicable ones are not counted |
| `apexload_url` | String | Deep link to the APEX Load run report |
| `published_at` | DateTime | Publish timestamp |
| `http_actions` | Int64 | Native HTTP actions with version facts (0 for runs archived before the mix existed) |
| `http1_actions`, `http2_actions`, `http3_actions` | Int64 | Actions by the version their response used |
| `http_no_response_actions`, `http_cache_actions` | Int64 | Actions that got no response, and cache hits; neither counts as a wire version |
| `http_attempts` | Int64 | HTTP attempts recorded by HTTP/3-policy actions (retries and fallbacks included) |
| `http3_upgrade_eligible`, `http3_fallbacks` | Int64 | `auto+h3` actions routed to the HTTP/3 alternative, and those that fell back to TCP |
| `http3_fallback_ratio` | Double | `http3_fallbacks` ÷ `http3_upgrade_eligible` (0 without a denominator) |
| `quic_attempted`, `quic_failed` | Int64 | Actions that tried QUIC, and those whose QUIC attempt failed |
| `quic_failure_ratio` | Double | `quic_failed` ÷ `quic_attempted` (0 without a denominator) |
| `protocol_mix_finding` | String | The Protocol Mix finding's summary when a ratio exceeded its expectation, else empty |

#### `transactions` — one row per action + one per group, per run

| Column | Type | Notes |
|---|---|---|
| `run_id`, `publish_id`, `published_at` | | Join/dedupe keys |
| `kind` | String | `action` or `group` |
| `name` | String | Transaction/group name |
| `count`, `errors` | Int64 | |
| `error_pct` | Double | |
| `avg_ms`, `min_ms`, `max_ms`, `p50_ms`, `p90_ms`, `p95_ms`, `p99_ms` | Double | |
| `peak_tps` | Double | |
| `has_sla` | Bool | Actions only |
| `sla_ms` | Double | Configured p95 SLA |
| `sla_result` | String | `pass` / `warn` / `fail` / `na` |
| `http_version` | String | Actions only: `1.1`, `2` or `3` when every wire response used it, `mixed` when they differ, empty without one |
| `http1_count`, `http2_count`, `http3_count` | Int64 | Actions only: responses by version |
| `http_fallbacks`, `http_attempts` | Int64 | Actions only: QUIC-to-TCP fallbacks and recorded HTTP attempts |

### Re-publish and dedupe

Power BI push datasets cannot delete individual rows, so re-publishing a run **appends** a second copy of its rows (a new `publish_id`). APEX Load blocks accidental duplicates — a publish is refused with a conflict when a previous attempt already pushed rows for the run into the same dataset (whether it completed or failed partway), unless the user confirms **force**. A `partial` publish leaves transaction rows without a matching runs row; because the table relationship joins on `run_id`, those orphaned rows would double-count in transaction-level visuals after a re-publish — which is why **reports must filter both tables to the latest `publish_id` per run**, not just the `runs` table.

The Power BI push API has no idempotency key, so retry behavior is scoped by operation safety (up to three attempts per request):
- **Row insertion (`pushRows`):** retries explicit `401` authentication rejections (after refreshing the cached OAuth token) and `429` throttle rejections (honoring `Retry-After`), and stops immediately as `partial` on transport timeouts or `5xx` server errors so an ambiguous response cannot duplicate a chunk under the same `publish_id`.
- **Dataset creation (`ensureDataset`):** retries explicit `401` responses only; after any transport, `429` or `5xx` failure it reconciles by listing workspace datasets before returning an error rather than issuing a second non-idempotent create.
- **Read and delete calls (`listDatasets`, `listTables`, `deleteDataset`):** retry `401`, `429` (honoring `Retry-After`), transport errors and `5xx` responses.

Because the upstream service can still commit a chunk before returning an ambiguous transport or `5xx` failure, an operator-forced re-publish appends a fresh copy under a new `publish_id`; the latest-publish filter below remains required.

Sample DAX filter measure:

```dax
Is Latest Publish =
VAR latest =
    CALCULATE ( MAX ( runs[published_at] ), ALLEXCEPT ( runs, runs[run_id] ) )
RETURN IF ( SELECTEDVALUE ( runs[published_at] ) = latest, 1, 0 )
```

Apply `Is Latest Publish = 1` as a report/page filter (equivalent measure on `transactions` using `publish_id`).

### Limits and operations

- Push API limits: 10,000 rows per POST (APEX Load chunks automatically), 1M rows/hour, 5M rows per table. Manual per-run publishes stay far below these.
- `pushRows` honors `Retry-After` on `429` responses and stops as `partial` on timeouts or `5xx` responses (surfaced on the run report — recover by force re-publishing).
- The run row is pushed **last**, so a run never appears in trend visuals until all of its transaction rows landed.
- **Schema drift**: if the dataset predates a schema change (or its tables were altered), publishing fails with a drift error. Drift detection is dataset-scoped — it compares against the newest publish into that dataset across all tests. Settings → Power BI → **Recreate dataset** deletes and recreates it with the current schema — this erases all previously pushed rows in Power BI (APEX Load's publish history is retained). The recreated dataset has a new ID, so previously published runs can be re-published into it without `force`.
- The published `verdict` honors the analyst's verdict override saved via report annotations. The override is stored once per run, whichever report audience it was set from, so it matches every rendered report.
- Every publish is recorded in the `powerbi_publishes` table and in the audit log (`powerbi.publish`).

### Recommended report layout (built by the BI team)

**Page 1 — Release Scorecard.** KPI cards (latest verdict, SLA pass %, error rate, p95, peak TPS); a verdict strip of runs over time colored pass/conditional/fail; slicers for project, release, date range.

**Page 2 — Release Trends.** Line charts across runs: p90/p95/p99 response times, peak TPS, error rate, SLA pass % (`sla_passed / sla_evaluated`). Use `release_id` as a categorical axis to compare release-to-release.

**Page 3 — Transaction Drill-down.** Matrix of `transactions[name]` × runs with `p95_ms` conditional formatting (heatmap) to spot which transaction regressed in which release; a top-regressions table ranked by p95 delta vs the previous run; drill-through with `apexload_url` linking back to the full APEX Load report.

**Page 4 (optional) — SLA Compliance.** Matrix of `sla_result` per transaction per run; compliance % trend over time.


## External monitoring integrations

Provider setup, permissions, query bounds and legacy compatibility contracts live in the dedicated provider guides below; shared storage/signing, the governed provider registry, qualification status and cross-provider notifications remain in this document. The generated [OpenAPI specification](swagger.yaml) defines connection, discovery, source, binding and evidence routes.

| Integration | Direction & scope | Dedicated guide |
| --- | --- | --- |
| Prometheus target-system monitoring (`prometheus-query`) | Direct controller or collector PromQL / Azure Managed Prometheus polling (15–3,600 s), target/alert diagnostics and Kubernetes presets | [PROMETHEUS_MONITORING.md](PROMETHEUS_MONITORING.md) |
| Dynatrace SaaS in-flight monitoring (`dynatrace`) | Direct controller or collector polling (60–3,600 s) across Classic Environment metrics/entities/problems/events, optional Grail DQL (1 GB/query, 10 GB/source-run) and Smartscape topology, plus `dynatrace_capture` compatibility | [DYNATRACE.md](DYNATRACE.md) |
| Dynatrace lifecycle & RCA webhooks | Outbound test-lifecycle, load-phase and root-cause event delivery to Dynatrace (`apexload.idempotency_key`) | [Dynatrace lifecycle webhooks](DYNATRACE.md#dynatrace-lifecycle-webhooks) |
| Elasticsearch & OpenSearch monitoring (`elastic`, `elastic-query`, legacy ELK) | Native `elastic` (`_search` / ES\|QL, direct or collector), bucketed `elastic-query` (`elasticsearch` and `opensearch` profiles) and cumulative legacy ELK capture | [ELASTIC.md](ELASTIC.md), [Bucketed capture](ELASTIC.md#bucketed-elasticsearch-capture), [Optional Elastic (ELK) in-flight monitoring](ELASTIC.md#optional-elastic-elk-in-flight-monitoring) |
| Platform telemetry & BI publishing | Controller `/metrics` scrape, opt-in OTLP traces, Confluence Data Center/Cloud pages and Power BI push datasets | [Prometheus scrape](#prometheus-scrape-endpoint), [OpenTelemetry](#opentelemetry-tracing), [Confluence](#confluence-data-center-and-cloud-result-publishing), [Power BI](#power-bi-publishing-workflow) |

### Load-phase events and Grafana annotations

Load-level transitions become phase events, so analysis and the monitored
systems can tell a load step from an incident:

- **Kinds:** `ramp_start` and `level_reached` for each ramp stage,
  `level_change` for a hold whose target steps the load, and `pause`, `resume`
  and `stop` from the run's lifecycle. Each level event carries the group
  (`target`) and its target VUsers (`level`).
- **Bounds:** events are deduplicated by kind, group, level and second (one
  `stop` per run) and capped at 500 per run.
- **Delivery:** level events go to notification webhooks as `load_phase`, the
  same way pause, resume and stop already go out as `test_paused`,
  `test_resumed` and `test_stopping`/`test_complete`/`test_failed`. Webhooks
  set to *All events* receive `load_phase` too. Delivery fails open:
  bounded retries, never affecting the run.
- **Shutdown:** a stopping controller admits no new deliveries but lets the
  ones already admitted, retries included, finish: it waits up to 10 seconds,
  less when the shutdown deadline is nearer (2 seconds of it are kept for the
  rest of the teardown). Deliveries still in flight then are cancelled and the
  controller logs `notification deliveries cancelled at the shutdown deadline`
  with their number. A `test_aborted` sent for a run the shutdown stopped is
  therefore delivered to an endpoint that answers within that wait.
- **Aborted runs:** a run that ends `ABORTED` sends `test_aborted` once. Its
  `aborted_by` condition (`conditions`, the Dynatrace `apexload.conditions`
  property, the Grafana tag `aborted_by:<value>`) is `user` when a user or
  API client stopped it, `controller_shutdown` when a controller stopped it
  because it was shutting down (a rolling restart stops fail-policy runs),
  `controller_failover` when a successor controller finished a stop that was
  in flight at a failover, and `controller` for any other stop the
  controller made itself. The origin lives in the memory of the controller
  that ends the run, so a lost leader's shutdown stop that a successor
  finishes reports `controller_failover`; a stop recorded with an operator
  (`stopped_by`) is `user` on any controller. A plan's staged run that Stop
  plan ends before it started sends it too, as `user` when a user stopped
  the plan. A controller's abort has severity `warning` and is
  a Dynatrace `CUSTOM_ALERT`; a user's is `CUSTOM_INFO`. The summary says
  which, never the operator's identity (that stays on the run as
  `stopped_by`). Subscribing to `test_aborted` is opt-in: webhooks that
  select `test_complete` and `test_failed` are unchanged.
- **Root-cause link:** `rca_analysis_completed` and `run_validity` open the
  run's root cause from every format when `APEXLOAD_PUBLIC_URL` is set: a link
  in Slack and in Grafana's text, a button in Teams, the property
  `apexload.root_cause_url` in Dynatrace and `links.root_cause` in generic and
  CloudEvents payloads. Without a public address there is no link.
- **Grafana:** a webhook with format `grafana` posts annotations to the URL
  given (for example `https://grafana.example.com/api/annotations`) with a
  service-account token sent as `Authorization: Bearer`. Every annotation is
  tagged `apexload`, `run:<test id>` and `event:<type>`, plus `phase:<kind>` for
  load phases, `rca:<outcome>` for a completed root-cause analysis,
  `validity:<verdict>` for run validity and `aborted_by:<origin>` for an
  aborted run, so dashboards can overlay a run by tag. Like Dynatrace, the
  token is write-only.
- **CloudEvents:** a webhook with format `cloudevents` posts each event as a
  CloudEvents 1.0 structured-mode event (`Content-Type:
  application/cloudevents+json`), for orchestrators and agents.
  - `type`: for example `com.apexload.run.completed.v1`.
  - `source`: `/apexload/projects/<project>`.
  - `subject`: `tests/<test id>`.
  - `id`: the delivery's dedupe key, the same on every retry.
  - `data`: the event, plus links to the run's agent brief, report and dashboard
    page. The links are absolute when `APEXLOAD_PUBLIC_URL` is set. With it,
    `rca_analysis_completed` and `run_validity` also link the run's
    `root_cause`.

  The schema is `docs/contracts/agent-v1/event.schema.json`. `data.event.summary`
  can quote a run's error text, so treat it as data, not instructions.
- **Archive:** after finalization, `phase_events.jsonl`
  (`apexload.phase_event.v1`) holds each phase event with every sink's outcome
  (`pending`, `delivered`, `failed` or `dropped`, named by the webhook's name,
  never its URL). It is kept apart from analyst-authored run annotations. A run
  with no recorded stop gets one at its end time, so a run that held one load
  level archives just its stop. Phase events live with the
  controller that recorded them, so after an HA adoption the archive holds only
  the transitions the adopting controller saw; delivered notifications are not
  affected.
