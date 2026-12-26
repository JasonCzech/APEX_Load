# APEX Load — Enterprise Performance Testing Platform

## What This Is
Kubernetes-native performance testing platform replacing LoadRunner Enterprise.
Go-based load engine using goroutines as virtual users, with a deterministic
assisted-authoring engine (and an optional policy-gated AI agent for Runtime settings
guidance, disabled by default), a React dashboard, and a Prometheus/Dynatrace telemetry pipeline.

## Architecture Overview
- **Load Generators** (Go): VUsers are goroutines. Autoscaled Kubernetes targets use KEDA (typically min 2, configurable max); non-autoscaled local targets are static. Target: 10k VUsers/pod for HTTP (design target, not yet benchmarked).
- **Test Controller** (Go): Orchestrates tests, distributes VUsers across generators, aggregates metrics via gRPC streams; supports optional multi-controller horizontal scale-out (`APEXLOAD_CONTROLLER_SCALE_OUT=true`) with slot `0` primary, slot `1..N-1` worker execution leaders, and 1-hop authenticated peer forwarding.
- **Assisted-Authoring Engine** (Go): Produces and repairs JSON DSL drafts from OpenAPI specs, HAR files, and recordings using a deterministic-local provider. The MCP server exposes these as agent tools in its `full` toolset (`APEXLOAD_MCP_TOOLSETS=full`); its default `agent` toolset is the curated, verdict-first result tools (see `mcp/README.md`). An optional AI agent (`openai_compatible`, `anthropic`, or `gemini`) for Runtime settings Q&A and server-validated setting proposals can be configured under **Settings → AI agent** (disabled by default, governed by `APEXLOAD_AI_*` policy, envelope-encrypted credentials via `pkg/keywrap`, and host-masked minimized config context; see [docs/swagger.yaml](docs/swagger.yaml) for routes).
- **Dashboard** (React 18 + TypeScript + Recharts): Real-time WebSocket-fed monitoring.
- **Telemetry**: Prometheus scrape + W3C `traceparent` propagation + Dynatrace event webhooks + opt-in OTLP traces for controller HTTP, test lifecycle/orchestration, sampled engine actions, and controller↔generator gRPC. Percentiles come from mergeable duration sketches (`engine.DurationSketch`), each within 0.5% of the value at its rank; t-digests are still sent and stored beside them for older peers and archives. OpenTelemetry metrics/log export is not implemented.
- **Storage**: SQLite by default (`apexload.db`); PostgreSQL is an optional enterprise backend (via pgx). Live state is in-memory with optional Redis/Valkey for HA. Archives are written to the local filesystem; S3/Azure Blob/GCS are optional enterprise backends.
- **Deployment**: Kustomize manifests for local/kind (`deployments/k8s/local*`), production on-prem (`deployments/k8s/onprem`: gRPC mTLS+token, TLS ingress, dedicated metrics port, PSA restricted, scoped network policies), production AKS (`deployments/k8s/aks`: workload identity, KEDA, ingress), and EKS (`deployments/k8s/eks`), each with `*-ha`, `*-scaleout`, and related overlays; Terraform IaC for the Azure stack (`deployments/azure/terraform`: AKS/ACR/PostgreSQL/Redis/Blob/Key Vault) and the AWS stack (`deployments/aws/terraform`: EKS/ECR/RDS/ElastiCache/S3/EFS/KMS). Generator fleet scales via KEDA + `dns://` headless-service discovery. Azure App Service uses the launcher in `deployments/azure/appservice/` with PostgreSQL and static generator targets. A Helm chart for Kubernetes/AKS enterprise installs lives in `deployments/helm/apexload` (including `controller.scaleOut.*` for slot-partitioned scale-out). (No operator/CRDs yet.) System administrators can additionally register N external clusters (generic Kubernetes via a ServiceAccount token, AKS via an Azure AD service principal) from the dashboard and set per-pool CPU/memory and node placement — see [docs/CLUSTERS_AND_CLOUD.md](docs/CLUSTERS_AND_CLOUD.md). Node reads for pool/zone discovery need the opt-in `deployments/k8s/aks/node-read.optional.yaml` ClusterRole; everything degrades gracefully without it.

## Module Path
`github.com/jasonczech/apexload`

## Project Structure
```
cmd/
  generator/     — Load generator binary (deployed as StatefulSet pods)
  controller/    — Test controller + API server binary (Deployment; HA replicas are opt-in with APEXLOAD_CONTROLLER_HA + shared storage)
  apexctl/       — CLI tool for running/managing tests
  apexload-record-agent/ — Local browser-recording bridge agent (run on operator workstations)
  apexload-collector-agent/ — Monitoring collector agent (controller heartbeat + host-metric packs)
  apexload-java-host-facade/ — Experimental loopback facade for dedicated broker execution
  apexload-java-vuser-runner/ — Java Vuser runner bridge (external-runner container for `java_vuser`)
  apexload-java-host-supervisor/ — Experimental dedicated Java execution-pod PID 1 supervisor (not enabled by default)
  apexload-java-host-broker/ — Experimental mTLS broker for dedicated Java pods and externally attested cleanup (not enabled by default)
  apexfault-target/ — Authenticated independent HTTP traffic counter for disposable fault trials
  apexrca-sut/   — System under test of the root-cause lab (`scripts/rca-lab`): gateway, service, Kafka consumer and exporter with faults set on a loopback-only port; not part of the product
  apexllm-target/ — Configurable mock LLM streaming and continuous-batching target for local trials
  apexbench/     — Controlled local performance-evidence harness (`make performance-smoke`)
  datamodeldoc/  — Code generator for docs/DATA_MODEL.md
  dslschema/     — Code generator for docs/dsl.schema.json + DSL_ACTION_REFERENCE.md
  swaggergen/    — Code generator for docs/swagger.yaml + docs/api-endpoint-catalog.json
  openapits/     — Code generator for the dashboard's TypeScript API contract from the OpenAPI document
  agentschemagen/ — Code generator for the agent-v1 contract schemas in docs/contracts/agent-v1
  rcacatalog/ — Code generator for the dashboard's root-cause wording (`dashboard/src/types/generated/rcaCatalog.ts`) from the title and text tables in `pkg/api` and `pkg/rca/signatures`, regenerated by `go generate ./pkg/api`; `-check` exits non-zero when it is stale
  reportcatalog/ — Code generator for the dashboard's report block catalog and shared report vocabularies (`dashboard/src/types/generated/reportBlockCatalog.ts`) from `pkg/api/report_block_catalog.go`, regenerated by `go generate ./pkg/api`; `-check` exits non-zero when it is stale
  webcoverage/   — Generator for the LoadRunner import coverage docs (`docs/LOADRUNNER_COVERAGE.md`)
  storeoverlay/  — Generator for pkg/api's test store overlays (`pkg/api/store_overlay_test.go`)
  apitestshards/ — Plans pkg/api test compiles that fit a 16 GB CI runner: `go test -overlay` files that leave out test files a group does not use; run through `scripts/ci/go-test-api.sh`
pkg/
  protocol/      — Protocol plugin interface + registry
  protocol/http/ — HTTP/1.1 + HTTP/2 protocol implementation
  livetable/     — Bounded run- and project-scoped native queues and Shared columns tables with exact operation receipts
  engine/        — VUser goroutine engine, metrics collection, pacing
  dsl/           — JSON DSL parser, type definitions, action catalog
  controller/    — Test orchestration, scheduling, distribution, aggregation
  contentmutation/ — Local content mutation ordering and cache publication fences
  runcontract/   — Passive run, workload, goal, and SLA contracts shared by server and clients
  distributed/   — Generator-side gRPC worker (controller ↔ generator)
  api/           — REST API server, WebSocket hub, test runner, middleware
  api/static/    — Embedded dashboard build output (from dashboard/)
  storage/       — SQLite (default) / PostgreSQL persistence layer
  archivecontract/ — Passive archive integrity and source-coverage contracts
  recorder/      — HTTP recording + HAR conversion + browser recording
  recordingprofile/ — Project recording profiles (VuGen-style recording options) shared by the recorders and HAR import
  qrcode/        — Dependency-free QR code drawing for short texts (the Recording Agent phone setup URL)
  convert/       — Multi-format import hub (LR archive, Bruno, JMeter, k6, DevWeb, HAR, OpenAPI, WSDL, Postman, AsyncAPI, TruClient, SAP GUI, Java-family imports)
  selector/      — Shared element-selector model (CSS/XPath/role/text) + replay self-heal
  scrub/         — PII/credential redaction for recorder artifacts and HAR exports
  harsynth/      — Synthetic HAR 1.2 from retained browser network evidence (never invents timings or content)
  browserresource/ — Portable retained browser-resource page contracts and wire decoding
  refkey/        — Human-readable, environment-aware reference keys
  buildinfo/     — Build metadata (version/commit/build-time) via -ldflags
  config/        — Configuration types
  kubeops/       — Kubernetes operations (generator pod restart/drain, scaling, node/quota reads).
                   Pluggable auth via TokenSource: in-cluster service-account file, static
                   token, or Azure AD service principal for AKS. NewRemoteClient reaches
                   registered external clusters; see docs/CLUSTERS_AND_CLOUD.md.
  recordagent/   — Local recording-agent runtime (Playwright/Chromium provisioning + bridge)
  recordbridge/  — Standalone recording bridge and shared recording/replay session services
  deviceprovider/ — Device observer providers (generic, local): plan the Appium session, read back the device session record; depends on neither engine nor API
  collectoragent/ — Monitoring collector with signed jobs, sealed credentials, Linux/Prometheus, SSH, OTLP and restricted Java packs
  compute/       — Provider-neutral async capacity backends (Kubernetes, Azure Container Apps/Jobs, Azure Container Instances, ECS Fargate)
  telemetry/     — Opt-in OpenTelemetry tracing setup + HTTP instrumentation (off unless APEXLOAD_OTEL_ENABLED)
  telemetrypolicy/ — Pure telemetry policy receipts, validation, and hashing
  trafficprofile/ — Production time-series parsing, normalization, shaping, and runtime profile contracts
  debugserver/   — Optional net/http/pprof listener, gated by APEXLOAD_PPROF_ADDR
  runtimetuning/ — GOMAXPROCS/GOMEMLIMIT resolution from cgroup limits
  perfevidence/  — Controlled local performance probes + component evidence reports
  analysis/      — Shared validated metric-point model and time-series correlation primitives
  metricsemantics/ — What each shipped or common monitoring metric measures (evidence kind, polarity, bound, unit, role); the only such table, pure, read by root-cause analysis before name keywords
  rca/           — Pure root-cause analysis engine (workload qualification, run validity, budgets, onset detection, typed run graph, signatures and hypotheses, capacity, v2 assessment); no storage, provider or HTTP imports
  prometheus/    — Governed PromQL target monitoring and Azure managed Prometheus query adapter
  monitorprovider/ — Provider-neutral monitoring topology, diagnostics, coverage, cursors, and the governed provider registry (dispatch through it; never compare provider names)
  deeplink/      — Provider link templates (HTTPS on the connection's own hosts, four placeholders, identifier values percent-encoded) and the shared provider-link target check
  monitorcontract/ — Passive retained monitoring DTOs for historical data; executable retired providers are archived
  elastic/       — Governed Elasticsearch/OpenSearch query clients, discovery, signal normalization, and test monitoring
  dynatrace/     — Dynatrace SaaS Classic and Grail client, governed discovery, bounded queries and typed test monitoring
  Java execution stack:
  javarunner/    — Shared policy-enforcing Java Vuser primitives (classpath, command, containment);
                   deliberately depends on neither dsl nor protocol so authoring and execution share it
  javasidecar/   — Credential-minimized loopback HTTP contract to the external Java Vuser runner container
  Secrets, credentials, and disclosure:
  secretstore/   — Project-scoped secret providers (env, Azure Key Vault, AWS Secrets Manager) + migration
  keywrap/       — Protocol-neutral envelope-key wrapping (master key, Azure/AWS KMS providers)
  credential/    — Source-neutral credential naming/classification shared by importers, scrub, and paramize
  scriptdisclosure/ — Irreversible disclosure-safe projections of executable scripts
  identitypolicy/ — Binds process credentials to operator-approved remote identities before token use
  netpolicy/     — Shared outbound-network trust decisions (public-IP / SSRF guard)
  hostnet/       — Host file/socket limits and scoped UDP-drop evidence for HTTP/3 runs
  Import and asset plumbing:
  dslwalk/       — Bounded deterministic traversal of every action incl. nested control flow
  importsession/ — Importer-neutral protected policy-governed inspection sessions
  librarycontract/ — Portable library transfer and import response contracts
  importartifact/ — Content-addressed, encrypted immutable source bundles for governed runners
  fileasset/     — Bounded local file/asset opening for import paths
  llmperf/       — Pure LLM inference dataset normalization, synthetic prompt generation, unit economics, capacity planning, and bootstrap run comparison
  internal/      — Cross-package internal guards: archiveingest, archivequota, boundedcache, boundedtext, diskspace,
                   filelock, llmfixture, subprocessguard, zipbounds, winfs (Windows private ACLs, file IDs and
                   handle-relative rename/remove); paritytest is the test-only LoadRunner web
                   parity harness (fixture server, expected requests, one-iteration replay)
api/
  proto/         — gRPC protobuf definitions (controller ↔ generator)
dashboard/       — React 18 + TypeScript + Recharts SPA
  src/components/ — Header, TestHub, TestExecution, StatusBadge, CreateTestModal
  src/hooks/      — useWebSocket (real-time), useApi (REST client)
desktop/         — Wails native client shell embedding the controller API + dashboard
mcp/             — Python MCP server: curated agent-brief tools by default, the REST API as tools with APEXLOAD_MCP_TOOLSETS=full
deployments/
  k8s/           — Kubernetes manifests (Kustomize overlays: local, local-kind, onprem, aks, eks, plus `*-ha`, `*-prometheus`, and `*-java-vuser` variants)
  helm/          — Helm chart (apexload) for Kubernetes/AKS enterprise installs
  docker/        — docker-compose stack for local multi-service runs
  azure/
    terraform/   — Azure IaC (AKS, ACR, PostgreSQL, Redis, Blob, Key Vault)
    appservice/  — Node.js launcher wrapper for Azure App Service deployments
  aws/
    terraform/   — AWS IaC (EKS, ECR, RDS, ElastiCache, S3, EFS, KMS)
.github/workflows/ — Authoritative CI/CD workflows (repo root)
```

The `pkg/` listing above is machine-checked: `check_package_inventory` in
`scripts/check-docs.py` fails the CI documentation job if a top-level `pkg/`
directory has no entry line of its own in the `pkg/` section of this block, so a
new package means a new line here. Only that section counts, and only a line
whose first token is the directory name — a mention elsewhere in the fence
(`cmd/controller/`, the top-level `api/` tree) or a nested entry like
`api/static/` does not stand in for the package's own line.

## Key Design Decisions
- 1 goroutine = 1 VUser. Frames on the way to think time and pacing stay
  small (`vuserRun`, `lifecycleRun`), so the GC can shrink the stack of a
  VUser parked between actions or in pacing to 8 KB
  (`vuser_parked_stack_test.go`); waits inside an action keep it larger
- Metrics via buffered channels (cap 10,000) — zero-lock hot path
- Protocol plugins compiled in (not Go runtime plugins)
- `sync.Pool` for request/response buffers to reduce GC pressure
- Duration sketch (`engine.DurationSketch`) for streaming, mergeable percentiles
- JSON DSL scripts — no proprietary language
- Prometheus scrape metrics, W3C `traceparent` propagation, Dynatrace event webhooks, and opt-in OTLP control-plane/action traces; OpenTelemetry metrics/log export remains out of scope
- Real-time Network Latency monitoring via concurrent TCP dialer
- "Soft Pause" execution gate (pauses between actions to preserve transaction integrity)
- Manual timer-based duration management to support robust pause/resume

## Protocol Interface
All protocols implement `pkg/protocol.Protocol`. Each protocol package registers itself via `protocol.Register` in its package `init()` and is compiled into standard binaries via blank imports in `pkg/protocol/builtin/builtin.go`.
Bundled and compiled into the standard binaries via `pkg/protocol/builtin`: HTTP (http/1.1, http/2, http/3),
SOAP (+ WSDL import), Java-over-HTTP (`java_http`, bounded codec MVP), Java Vuser sidecar bridge
(`java_vuser`, external-runner; governed and disabled unless runner config enables it), WebSocket,
gRPC, JMS Solace, JMS IBM MQ, JMS Azure Service Bus (real adapter opt-in via
`-tags jms_servicebus_real`), Kafka (produce/consume/request-reply; in-memory mock broker by default,
real franz-go network adapter opt-in via `-tags kafka_real`; Event Hubs Kafka-endpoint via
`config.kafka.profile: eventhubs`), Azure Event Hubs (native `eventhubs` protocol, producer-first:
`eventhubs_produce` + observer-probe `eventhubs_consume`; in-memory mock by default, real
azeventhubs/AMQP adapter opt-in via `-tags eventhubs_real`), database (SQL query/exec/transactions),
network (DNS/TCP/UDP/FTP/SMTP/POP3/IMAP/LDAP), browser (replay + canary diagnostics), and
appium (a device observer: one real device or simulator driven through an Appium server's WebDriver
API while the HTTP groups supply the load).
Bruno Runner is retired and excluded from builds; its source is preserved under `_retired/bruno-runner`. Native Bruno HTTP import remains available.
`sap_gui` actions are authorable/importable via the DSL catalog but have no registered runtime
protocol and cannot be executed.

## Script DSL
JSON-based. Template namespaces: `{{run.id}}` (managed test ID), `{{env.KEY}}`, `{{data.source.col}}`, `{{var.name}}`,
`{{param.name}}`, `{{secret.name}}` (and a secret's plain bound value, `{{secret.name:field}}`), `{{file.name}}`, plus built-in functions under `{{fn.*}}`/`{{fake.*}}`
(e.g. `fn.uuid()`, `fn.timestamp.unix()`, `fn.timestamp.iso8601()`, `fn.random(min,max)`, `fn.random_string(n)`, `fake.email()`).
Sections: config, data_sources, init, actions, teardown.
The per-action-type contract is declared in the action catalog (`pkg/dsl/catalog*.go`), which drives
validation, dashboard editor metadata, `GET /api/v1/dsl/actions`, and the generated artifacts
`docs/dsl.schema.json` plus `docs/DSL_ACTION_REFERENCE.md`. After catalog changes, run
`go generate ./pkg/dsl`; freshness is test-enforced.
Runtime settings (`config.*`) are described by the config catalog (`pkg/dsl/config_catalog.go`), served by
`GET /api/v1/dsl/config-catalog`: each field's group, scopes, protocols, options and Default. A Default is
what the runtime does when no layer sets the field (omit it when unset is a distinct behaviour). Parity tests
pin it: `pkg/dsl/config_catalog_runtime_parity_test.go` (runtime defaults, validator options, a reviewed
table of every stated Default) and `pkg/engine/config_catalog_runtime_defaults_test.go` (adapter constants).
The catalog feeds the generated dashboard field tables (`dashboard/src/types/generated/runtimeConfigCatalog.ts`,
written by `go generate ./pkg/dsl`). A new or renamed `ScriptConfig` field or section must change together:
`pkg/dsl/config_catalog.go`; the runtime override path grammar (`allowedScriptConfigOverrideSections` and
`normalizeOneRuntimeOverrideField` in `pkg/api/runtime_overrides.go`, plus `runtimeProtocolOverrideSections`
for a protocol section); apexctl's local copy (`cliCanonicalOverrideField` in `cmd/apexctl/run_overrides.go`);
the credential lifecycle when the field holds a credential (the catalog's `Sealed` marker); and the
reference in `docs/RUNTIME_SETTINGS_PARITY.md#runtime-override-rows`. Parity tests fail on drift:
`TestConfigCatalogScenarioScopeMatchesRuntimeOverridePaths`, `TestConfigCatalogSealedMarkerMatchesRuntimeOverrideLifecycle`,
`TestRuntimeOverrideReferenceNamesEveryAcceptedSectionAndAlias` (`pkg/api`) and the dashboard
`*.parity.test.ts` files under `dashboard/src/components/runtime-settings/`. Runtime override rows
(`runtime_settings`, plan entry and session `runtime_overrides`) keep v1 whole-section semantics when
`override_fields` is empty; never change that for stored rows.

## REST API
The controller binary serves a REST API on `127.0.0.1:8080` locally (`:8080` when `APEXLOAD_ENV=production|prod`; configurable via `APEXLOAD_ADDR`).
The OpenAPI spec `docs/swagger.yaml` and endpoint catalog `docs/api-endpoint-catalog.json` are
generated from the controller routing layer by `cmd/swaggergen`; do not hand-edit them. After route
changes, run `go generate ./pkg/api`; freshness is test-enforced by `pkg/api`.

Use the dashboard Swagger page, `GET /api/v1/docs/swagger.yaml`, or
`GET /api/v1/docs/endpoint-catalog` for the complete current route list. Repository prose should
describe workflows and link to those generated artifacts instead of duplicating endpoint catalogs.

Report builder routes (see [docs/REPORT_BUILDER_GUIDE.md](docs/REPORT_BUILDER_GUIDE.md)): definitions and
project templates under `/api/v1/reports/definitions` (list is viewer, writes need project editor), the
run's shared draft at `/api/v1/tests/{id}/report/draft` (CAS on `expected_revision`), the viewer-level
`POST /api/v1/tests/{id}/report/compose` (definition + browser block snapshots → html/pdf/docx/pptx), and
run-end template outputs at `/api/v1/tests/{id}/report/auto-outputs`. The GET report routes take
`definition=` and answer with `X-Report-Not-Captured`.

## Testing Policy
Before every build or full API test-suite run, pull the latest `main` into the
task's working branch. In an isolated checkout, `git fetch origin main` followed
by integrating `origin/main` is equivalent. Resolve and review conflicts before
building or starting the suite, regenerate affected artifacts, and validate the
integrated code. Do not defer integration until after expensive validation.
Never discard or stash another agent's uncommitted work to do this; use an
isolated checkout when the shared checkout is dirty. This rule does not authorize
a full API suite when the user has restricted testing to targeted checks.
Finish dashboard asset generation before starting Go builds or tests that embed
those assets; do not run these steps concurrently.

Every new feature, bug fix, or refactor **must** include corresponding tests. This is a default
requirement — not optional. When adding or modifying code:
- Add unit tests for new functions and methods in `*_test.go` files alongside the source.
- Cover both the happy path and meaningful edge cases (empty inputs, error conditions, boundary values).
- During Go development, run the tests for the affected packages for fast feedback. The full `go test -timeout=20m ./...` suite remains a required CI merge gate; run it locally before merge when the change crosses package boundaries, affects shared infrastructure, or is likely to change behavior outside the directly affected packages.
- If a change touches the dashboard, verify UI behavior in a browser (type checking alone is insufficient).
- During dashboard development, run typecheck, lint, relevant unit tests, and the affected Playwright workflows in each impacted auth profile. The full dashboard checks remain a required CI merge gate; CI builds the embedded dashboard and runs both dev-admin and local-auth Playwright profiles. Run `cd dashboard && npm run test:cycle` locally before merge for broad UI changes or changes to shared workflows, authentication, routing, or build configuration. Do not replace browser verification with route-only smoke checks.
- Test files live next to the code they test (e.g. `pkg/engine/metrics_test.go` tests `metrics.go`).
- Compiling pkg/api with all of its tests peaks near 20 GB, so CI compiles it in groups (`scripts/ci/go-test-api.sh`, planned by `cmd/apitestshards`), each holding only the test files its tests use. The planner follows top-level names, so a pkg/api test that reaches another test file some other way (reflection, `go:linkname`, a name built at run time) compiles locally but not in its CI group; refer to helpers by name.
- Use table-driven tests where multiple input/output combinations exist.
- Do not mock internal packages unless required for isolation; prefer testing against real implementations.

## Schema Changes
The controller builds one baseline schema (version 100, `baseline`, with a per-dialect
fingerprint in `schema_migrations`) in an empty database, opens a database already at the
baseline, migrates one whose ledger is the baseline plus pending migrations, and refuses
anything else without changing it (repair mode, `APEXLOAD_SCHEMA_REPAIR=1`, is the one opt-in
change: it re-creates missing baseline indexes, triggers and trigger functions). Each dialect's
baseline is built from `schemaCreateTableStatementsFor(dialect)`, which declares boolean columns
through `dialect.booleanColumnDDL` (`pkg/storage/dialect_schema.go`), then put through
`rewriteSQL`; PostgreSQL also gets the foreign keys in `postgresForeignKeySpecs`.

**The baseline is sealed** (data-model remediation WP3.7). Its fingerprints are frozen in
`pkg/storage/schema_baseline_fingerprint_test.go` (`TestBaselineFingerprintIsFrozen`) and its
PostgreSQL index names in `pkg/storage/baseline_postgres_index_names.txt`; an edit to anything
that builds the baseline (`schemaCreateTableStatementsFor`, `schemaIndexes`, the baseline's
triggers, trigger functions, insertion-order sequences and foreign keys, or what `rewriteSQL`
makes of them) fails those tests, because every installed version-100 database would then be
refused (`fingerprint_mismatch`). Never update the sealed values and never edit the baseline:
revert the edit and write a migration. The baseline reference
(`pkg/storage/testdata/baseline_reference_*.json`, `TestBaselineMatchesMainFreshInstall`)
records what `origin/main` built before WP3.1 and is never regenerated either. Before the seal,
schema changes edited the baseline and developers recreated their databases; that no longer
applies: releases now upgrade existing databases by running migrations. (The seal was reopened
once, by owner decision on 2026-11-25, for the schema items of the end-of-program audit, while
no real install existed, and sealed again; `schema_baseline_fingerprint_test.go` records it.
That is not a precedent.)

**Every schema change is one migration.** Append one `schemaMigration` to `schemaMigrations`
(`pkg/storage/schema_migration_runner.go`; next version from 101, a unique lower-case name)
with explicit SQLite and PostgreSQL statements, sent as written with no rewriting, and a named
Go data step when existing rows need one (a new boolean column also needs its `rewriteSQL`
entry, because the store's queries are still rewritten; `TestPostgresSchemaBooleanColumnsRewriteToBoolean`
checks only the baseline, so extend it with that migration); pin its fingerprints in
`pinnedSchemaMigrationFingerprints` (`pkg/storage/schema_migration_runner_test.go`). A shipped
migration is never edited, reordered or removed; fix one with a new one. In the same change:
- regenerate the golden head catalogs `pkg/storage/testdata/schema-head.sqlite.json` and
  `schema-head.postgres.json` (the sealed baseline plus every migration) with
  `-update-schema-head-catalog` (commands in `pkg/storage/schema_golden_test.go`) and review the
  diff: from now on they move only with migrations;
- the Go struct field, and the table's column list and its values (the core tables keep one
  list each in `pkg/storage/core_table_columns.go`, plus their select and scan helpers);
- the column's revision tracking. The baseline's tracking triggers and functions (content
  revision, run change log, scheduler content, start admission) are sealed text built from
  frozen `baseline*` column lists (`pkg/storage/revision_tracked_columns.go`), so they never
  see a column a migration adds, and tracking one needs the migration-declared triggers and
  functions deferred below. Until then: a new `tests` column goes in `runChangeIgnoredColumns`
  (`TestRunChangeTrackedColumnsCoverTests`), and a writer whose change of it an HA follower
  must see also sets a tracked column of the row in the same `UPDATE`; a new authored
  `scripts`/`scenarios` (or scenario child-table) column stays out of `scriptAuthoredColumns`
  and `scenarioAuthoredColumns` (`TestTrackedColumnListsMatchTheSealedBaseline`), and its
  writer also changes an authored column or mints the row's `content_revision` in the same
  `UPDATE` (for a scenario child table, which has neither, the writer mints the parent
  scenario's `content_revision` in the same transaction); a new column on a scheduler-content
  or start-admission table is compared by neither revision's update triggers, so its writer
  also changes a baseline column of the row (`updated_at`) when the change must move the
  revisions; `scenario_scripts` has no `updated_at`, so its writer sets the parent
  `scenarios.updated_at` or mints the scenario's `content_revision` in the same transaction;
- the table's domain and every `*_id` column's classification for `cmd/datamodeldoc`
  (`pkg/storage/schemacatalog/domains.go`, `cmd/datamodeldoc/domains.go`), then
  `go generate ./pkg/storage` to regenerate `docs/DATA_MODEL.md`, and the dashboard bundle
  (`git add -f pkg/api/static`) because Help embeds it.

**The migration author handles existing rows.** The runner runs each pending migration once,
in its own transaction (statements, data step, ledger row); a failure rolls it back and fails
the start. It does not classify statements, defer constraints or back anything up: a new
constraint on a populated table ships with a data step that makes the rows valid, or it fails
the start. The hardening for changing an installed database deferred in PR #440 is still not
built: SQLite table rebuilds, retiring tables, indexes and other objects, statement-level
validation of migration SQL, migration-declared triggers, functions and online indexes
(repair mode, the drift report's repairable objects and `TestPostgresBaselineIndexNamesAreCurrent`
know only the baseline's), and checks for a rolling upgrade. Add the parts a migration needs with
the first migration that needs them; until then a SQLite constraint change writes its own
rebuild statements.

## Commit Policy
Before any commit, agents **must** obtain an independent, adversarial code review of the
exact changes being committed (isolated via staged diff, commit diff, or explicit file scope)
from a fresh reviewer subagent (`Model: "pro"` when supported; or a separate review session if
subagents are unsupported) other than the agent that authored the changes; self-review or
reusing a prior review thread does not satisfy this requirement. Fix every valid finding, low
severity included (or provide a concrete, technically verified refutation if a finding is
factually incorrect, and pass that refutation to the next fresh reviewer for verification).
Repeat the independent review and fix cycle with a fresh reviewer each round until an
independent review round finds no issues. Re-verify affected tests and builds against the
final changes (if re-verification requires any code or generated-artifact changes, obtain a
fresh review round on the updated changes), and commit only then.

Every independent review round **must** follow this protocol and include the written
**Verification Proof** in its review report (returned in-band via subagent message or session
output; do not create `docs/qa/reviews/` files for routine commit reviews) before reporting
any verdict:
1. **Read beyond the diff**: Read the full file for every modified function, type, or component, and trace at least one level of callers and callees across packages. Do not review diff hunks in isolation.
2. **Treat prior-round fixes and refutations as highest risk**: Assume bugs exist and try to falsify the code or refutation. Scrutinize lines added or changed to fix previous review findings—and independently verify any author refutations against the codebase—rather than merely checking whether prior comments were addressed.
3. **Required Verification Proof** (must be written out with `file:line` citations before listing findings or concluding zero findings; for non-code, documentation, or configuration changes, verify document links, referenced commands, and pipeline schemas, explicitly marking inapplicable code invariants as N/A):
   - **State & concurrency trace**: Every mutated struct, map, slice, channel, database row, or UI state; lock/transaction ownership; and behavior under concurrent access or mid-operation context cancellation.
   - **Boundary & failure matrix**: Behavior on `nil`/empty/zero inputs, numeric/size bounds, partial I/O, timeouts, and duplicate or retried execution.
   - **Contract & invariant check**: Caller/callee contracts, SQLite + PostgreSQL parity, OpenAPI/TypeScript/DSL schema parity, security/trust boundaries (`netpolicy`, `secretstore`, `scriptdisclosure`), and cleanup paths.
   - **Test falsification**: Concrete production failure modes or boundary cases that the current unit/E2E tests would fail to catch if the implementation were subtly broken.
4. **Actionable findings**: Order findings by severity (Critical, High, Medium, Low), each with exact `file:line`, a concrete trigger scenario, and the required fix.

## QA Review Records
Review records under `docs/qa/reviews/` and `docs/archive/qa-reviews/` are Markdown only, apart from
`import-fixture-matrix-2026-09-12/brokers.compose.yaml`, which `scripts/run-local-broker-integration.py`
reads. Git ignores everything else there (screenshots, Playwright traces, test logs, JSON captures,
archives). Keep raw evidence next to the record on disk or attach it to a CI run, and cite it
in the record as a code-span path, not a Markdown link, because `scripts/check-docs.py` fails
CI on links to untracked files. Never force-add evidence with `git add -f`.

## Dashboard Copy Conventions
- Labels use sentence case (`src/labelCasing.test.ts` ratchets Title Case leftovers).
- Action verbs: **Save** persists a form, **Apply** takes effect now without saving, **Create** makes a new object, **Add** appends to a list, **Cancel**/**Close** dismiss. Qualify a verb only when two savable things share a screen ("Save domain changes").
- Loading and empty are different states: `components/ux/LoadingState` ("Loading <things>…", one ellipsis character, `role="status"`) and `components/ux/EmptyState` ("No <things> yet." plus the next action).
- One name per Settings destination: page cards and both section lists read `SETTINGS_DESTINATIONS` titles (`destinationTitle`).
- Metric names and units come from `src/metricLabels.ts`: headers carry the unit in parentheses ("P95 (ms)"), values after the number ("1,006 ms").
- Say "VUsers" for virtual users and "load generator" for the machine that runs them; "pool" means a group of load generators.

## Build & Run
```bash
# Build default binaries into ./bin (generator, controller, apexctl, record-agent, collector-agent)
make build

# Run controller with API server + dashboard
./bin/controller    # serves on 127.0.0.1:8080 locally

# Run a test via CLI (direct, no controller)
./bin/apexctl run --script order-flow.json --vusers 100 --duration 5m

# Dashboard dev server (proxies /api to :8080)
cd dashboard && npm install && npm run dev   # http://localhost:4000

# Build dashboard into Go binary (embedded)
cd dashboard && npm run build   # outputs to pkg/api/static/

# Run tests
go test -timeout=20m ./...
```

## Build Cache Cleanup
Agents **must** clean up local and Docker build caches once all tasks in their session
that need those caches are complete, including builds, tests, browser verification,
and any follow-up fixes. Perform cleanup before reporting the session work complete;
retain caches while any dependent work remains.

- Clear Go build and test caches with `go clean -cache -testcache`, using the same cache configuration as the session's builds and tests.
- Remove disposable frontend build caches used during the session, such as `dashboard/node_modules/.vite` and `dashboard/node_modules/.vite-temp`, plus any session-created build-cache directories.
- Prune unused Docker build cache with `docker builder prune --all --force`; for separate Buildx builders used during the session, use `docker buildx prune --builder <name> --all --force`.
- Preserve source changes, dependencies (`node_modules`, Go module downloads), deliverable build outputs, images, containers, volumes, and application data. Do not use `docker system prune` for this cleanup.
- Do not clear shared local caches while another active build or agent still needs them. Defer that cleanup until the shared work is complete, and report any deferred or permission-blocked cleanup in the final response.
- Verify cleanup completed and briefly report the result, including reclaimed space when available.

## Browser Session Cleanup
Agents **must** close the browser sessions they open once all related work is done: tabs and
windows, and the browser processes behind them, such as Playwright or headless Chromium. Keep a
session open while related work still needs it, and leave sessions the user opened alone.

## Performance Targets
These are design targets, not yet backed by published benchmark artifacts. Do not cite as achieved.
- Harness overhead per transaction: < 50 μs
- VUsers per pod (HTTP): 10,000 on 4 vCPU / 8 GB
- Metrics latency (generator → dashboard): < 2 seconds
- Ramp-up rate: 500 VUsers/second/pod

## Tech Stack
Go 1.26.12+ | SQLite (default) / PostgreSQL 16 (optional) | Redis/Valkey (optional, HA) | React 18 + TS | Prometheus + gRPC | AKS / EKS / ECS Fargate / Azure Container Apps & Container Instances | Helm | Terraform
