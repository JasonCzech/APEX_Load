# Protocol Support

Current support boundaries and evidence for web/API, LLM inference (`llm_request` — see [LLM_PERFORMANCE_TESTING.md](LLM_PERFORMANCE_TESTING.md)), browser and mobile, messaging, Java Vuser, and SAP GUI execution.


## Web/API Execution Support Matrix

This document is the W1 evidence record for modern Web/API execution parity.

### API Surface

| Endpoint | Purpose |
| --- | --- |
| `GET /api/v1/scripts/web-api/support-matrix` | Code-owned Web/API support, benchmark envelope, diagnostics, and sample-project matrix. |
| `GET /api/v1/protocols/native-support-matrix` | Code-owned native protocol execution matrix covering WebSocket, gRPC, JMS Solace / Azure Service Bus / IBM MQ, and Apache Kafka. |
| `GET /api/v1/protocol-bundles/support-matrix` | Code-owned protocol-bundle entitlements, runner classes, and support matrix across Web/API, Database (`database`), Network (`network`), Oracle E-Business, Templates (`java_vuser`), and SAP GUI foundation. |
| `GET /api/v1/runtime-settings/support-matrix` | Unified runtime setting parity matrix, presets, report exports, and streaming/media execution decision across Web/API/browser protocols. |
| `POST /api/v1/scripts/import/sample` | Imports raw HTTP, cURL, and REST samples through the shared HTTP request finalizer. |
| `POST /api/v1/scripts/import/har` | Imports HAR requests while preserving ordered header occurrences and governed source review. |
| `POST /api/v1/scripts/import/postman` | Imports Postman collections with collection/folder/request inheritance resolved by the adapter. |
| `POST /api/v1/scripts/import/jmeter` | Imports JMeter plans (`.jmx`, a ZIP of plans, or a LoadRunner Enterprise JMeter `.usz`); HTTP samplers use the shared request finalizer while non-HTTP sampler routes retain their existing converters. |
| `POST /api/v1/scripts/import/k6` | Imports the statically proven k6 HTTP subset; APEX Load does not execute k6 JavaScript. |
| `POST /api/v1/scripts/import/openapi` | Imports OpenAPI 3.x or Swagger 2.0 JSON/YAML into a reviewable HTTP script draft. |
| `POST /api/v1/scripts/import/wsdl` | Imports WSDL into a reviewable SOAP script draft with generated operation envelopes. |
| `POST /api/v1/scripts/import/enterprise-script-archive` | Imports a bounded, path-safe enterprise ZIP and then applies its protocol-specific adapter. |
| `GET /api/v1/scripts/import/devweb/support-matrix` | Publishes DevWeb construct coverage and review requirements. |

OpenAPI and WSDL import endpoints retain the shared script-import envelope:

- `script` and `scripts`
- `warnings`
- `stats`
- `summary`
- `review_sections`
- `unsupported_elements`
- `repair_suggestions`

This keeps OpenAPI/WSDL acquisition aligned with HAR, JMeter, Enterprise Script Archive, sample, and DevWeb imports.

### Shared Request Import Pipeline

HTTP-producing adapters now converge on:

**source adapter → effective request → shared credential projection → shared DSL finalization/readiness → existing API workflow**

The source adapter still owns format-specific parsing, inheritance, schema/reference resolution, and recognition of source language constructs. The shared stages own runtime methods and limits, URL/header/auth/body projection, credential requirements, request-shaped action traversal, missing binding analysis, durable execution gates, and final DSL validation.

`header_list` is the authoritative logical occurrence list in the DSL and retains active duplicates, authored casing, and source order. The compatibility `headers` map is derived with the last case-insensitive occurrence winning, and map-only sources receive deterministic name order plus the informational `source_order_unavailable` diagnostic. HTTP transports may normalize header casing or order, combine protocol-compatible repeated values, and own framing headers. When a special header occurrence cannot retain its meaning—such as duplicate singleton, transport-owned, or protocol-incompatible connection headers—the importer omits the unsafe occurrence, records value-free fidelity evidence, and attaches a durable `import_review_required` gate; acknowledgement does not make the request executable.

HTTP version selection follows the native runtime contract: for protocol `http`, an empty `config.http.version` negotiates HTTP/2 or HTTP/1.1; protocol aliases `http/1.1`, `http/2` and `http/3` instead supply exact inherited defaults. A nonempty global setting takes precedence. Request leaves can omit `http_version` to inherit or explicitly select `auto`, `1.1`, `2`, `auto+h3` or `3`. Exact HTTP/2 uses HTTPS h2 or cleartext prior-knowledge h2c without HTTP/1 fallback. Null, empty and malformed leaf overrides are invalid. The HTTP/3 policies (`auto+h3` upgrades to an advertised HTTP/3 alternative; `3` requires HTTP/3 with no fallback) validate and save on every installation, and `HTTP/3`, `HTTP/3.0` and `h3` in `config.http.version` normalize to `3`; draft tokens such as `h3-29` are never a policy. Exact `3` is rejected on save with an `http://` URL, a TLS maximum below 1.3, a custom proxy or integrated (NTLM / Negotiate) authentication, and either HTTP/3 policy with network shaping. Both HTTP/3 policies run as a preview on installations that set `APEXLOAD_HTTP3=true` on the controller and every generator. Elsewhere a run whose requests resolve to an HTTP/3 policy is refused at admission (start, replay, scheduled launch, scale-out, replacement, recovery, CLI and local runs) with `HTTP/3 execution is not enabled on this installation`, naming the flag; distributed groups need generators advertising `native_http3_v1` (and `http3_upgrade_v1` for `auto+h3`). A script whose HTTP/3 policy every request overrides is not HTTP/3 work and runs normally. Exact `3` carries the `http`, `soap` and `java_http` protocols, SSE streams, run correlation and trace context; it shares cookies, the policy-partitioned cache, redirects, target policy and the per-host connection budget with the TCP policies, runs every redirect hop on HTTP/3, and fails rather than falling back: a failure names whether the request was `not_sent`, `possibly_sent` or `rejected_unprocessed`. Proxied routes, integrated authentication and network shaping are refused before sending. `auto+h3` starts on TCP and moves an origin to QUIC once a response advertises a same-host `h3` alternative (any port; requests carry `Alt-Used`). It stays on TCP for cleartext origins, integrated authentication, a TLS maximum below 1.3, proxied routes and origins whose QUIC attempt failed within `broken_ttl_ms`, and receipts name the reason (`http_version_selection_reason`). It falls back to TCP only when the request cannot have reached the target (`http_version_fallback: quic_connect_failed`), reruns an `H3_VERSION_FALLBACK` refusal on HTTP/1.1 only when that is replay-safe, retries a 421 from the alternative on TCP, and fails a `possibly_sent` request rather than repeat it. HTTP/3 receipts add `quic_connection` (new, reused, joining a connection still being opened, or `dial_failed`), `tls_resumed`, `attempt_count`, `quic_error_class` and `timing_availability`; TLS is part of the QUIC handshake, so ConnectTime includes it and TLSTime is 0. Policy pools share the VUser session and physical connection ceiling; cache entries remain distinct by policy. Replay reports an actual supported response version only from wire evidence, and cache hits do not establish a negotiated version.

Compressed responses (gzip, deflate, Brotli, Zstandard) decode through a process-wide workspace budget sized at one eighth of `GOMEMLIMIT` (256 MiB to 4 GiB). Each response reserves its whole decoding workspace at once and, when the budget is full, waits up to 10 seconds for other responses to finish instead of failing. Any wait is reported as `response_decoder_wait_ms` in the request's protocol evidence; a response that still cannot be admitted fails with a load-generator capacity error rather than a target error.

Supported HAR request observations become leaf policies according to the import's `http_version_mode` (HAR import, sample import, both recorders and browser-to-HTTP conversion): `upgrade`, the default, maps captured final HTTP/3 (`h3`, `HTTP/3`) to `auto+h3` and keeps HTTP/2 and HTTP/1.1 exact; `exact` maps captured HTTP/3 to `3`; `inherit` gives no request a leaf policy and reports dropped HTTP/3 as `h3_not_preserved`. Mapped HTTP/3 is reported per origin as `captured_h3`, and the observation stays in `http_version_capture`, apart from the policy. An origin that only advertised HTTP/3 keeps its captured versions; moving it to `auto+h3` is an explicit choice in import review's Transport panel, which sets one HTTP version for every request to an origin (nested requests included) after a preview and records the choice on each request. A draft HTTP/3 token (`h3-29`) is kept as the observation, replays on the inherited policy, and waits for review before promotion (`http3_draft_token`). A missing or unknown observation and HTTP/1.0 are capture-quality warnings: the request keeps the script's inherited policy and is not gated. Malformed values and contradictory recorder provenance retain durable review gates. Recorder exports identify client-to-proxy and proxy-to-origin observations separately; differing or unavailable legs require review, and legacy fabricated HTTP/1.1 values do not establish an observation. Browser captures (the browser recorder and browser VUser run HARs) name their source in the entry's provenance; import treats it as description only, and provenance that contradicts the entry's version is gated. HTTP/1.0 remains unsupported for native replay, and an HTTP/3 policy runs only where HTTP/3 execution is enabled. Original source artifacts remain available under their existing disclosure policy.

HTTP/3 observations: native replay records `alt_svc_h3_advertised` when a wire response advertises final HTTP/3 in `Alt-Svc`, without changing routing. HAR imports and both recorders raise one `origin_advertises_h3` info finding per HTTPS origin that advertised HTTP/3, saying whether any captured request used it; captured requests that used it follow `http_version_mode`. cURL's `--http1.1` maps to exact HTTP/1.1 and `--http2-prior-knowledge` on `http://` to exact HTTP/2 (h2c); `--http2` and `--http2-prior-knowledge` on HTTPS map to automatic negotiation, because curl still negotiates TLS requests through ALPN; `--http3-only` on HTTPS maps to exact HTTP/3 (`3`), and is gated on `http://` (`http3_requires_https`), through a proxy (`http3_with_proxy`) or with a `--tls-max` below 1.3 (`http3_requires_tls13`); `--http3` keeps the gate `curl_http3_race_not_modeled`, because replay does not model curl's HTTP/3-versus-TCP race, and records `auto+h3` as an approximate rewrite the author can accept (it has no effect on `http://`, as in curl); `--http2` on `http://` (curl's `Upgrade: h2c`), `--http1.0` and `-0` keep execution gates. A raw HTTP request line that names HTTP/3 stays an observation with the `raw_http_version_review_required` gate, because HTTP/3 has no text request line. DevWeb `rts.yml` settings that enable HTTP/3 replay raise a `devweb_http3_enabled` disclosure and are not mapped. See the [HTTP/3 and QUIC guide](guides/HTTP3_AND_QUIC.md) for operator configuration and `docs/HTTP3_IMPLEMENTATION.md` for the engineering architecture record.

HTTP/3 in results and authoring: archive events of native HTTP actions record the negotiated wire version, the fallback kind and the attempt count. Reports (HTML, PDF, CSV and the Run Report) count actions per version (plus no-response and cache), routing reason, fallback and QUIC error class, publish the fallback and QUIC-failure ratios with their denominators, split network phases by version, and raise a Protocol Mix finding when a ratio exceeds `config.results.protocol_mix` (defaults 5% and 5% at 20 samples). The live run carries the same run-to-date mix, distributed generators included, and Power BI dataset schema version 2 adds it. Runtime Settings and scenario groups expose the five `config.http.quic` fields with field-level bounds and a disabled state where a proxy, integrated authentication or shaping keeps requests on TCP; HTTP/3 conflicts are reported at the version fields; the capability note reads `http_runtime` from `GET /api/v1/scripts/authoring/capabilities`; and replay evidence offers to switch a request that saw an HTTP/3 advertisement to `auto+h3`. `apexctl script validate` notes a script's HTTP/3 requirement, and `apexctl run` and `wait` print the version mix. See the [HTTP/3 and QUIC guide](guides/HTTP3_AND_QUIC.md).

Credential handling covers URL components, every ordered header occurrence, typed auth, JSON, XML, form-urlencoded, multipart, and GraphQL. Converters preserve literal source values directly in the converted DSL without scrubbing or forced secret tokenization (except where vendor ciphertext lacks plaintext in the source or an input value is absent). Only live HTTP, browser, and mobile/tablet device recording offer opt-in `scrub_sensitive` capture scrubbing (default `false`; API-level `redact_sensitive` / `sanitize_sensitive` flags on HAR and sample imports redact `source_review` preview text only and never scrub the converted DSL). Operators can optionally apply `{{secret.NAME}}` bindings during import review or authoring; during replay and load test execution, values resolved through `{{secret.*}}` bindings are always hidden in outputs, traces, failure samples, archives, and logs. Literal credentials in the DSL are not secrets: they are redacted from that evidence only when `config.log.redact_run_evidence` is on (off by default).

#### Conversion dispositions

These dispositions describe the result of conversion, not the breadth labels (`supported`, `partial`, or `review_only`) used by source support matrices:

| Disposition | Meaning |
| --- | --- |
| `executable_exact` | The supported source behavior is represented without a known wire-semantic loss. Missing deployed values for valid `{{secret.*}}` references remain a dynamic execution preflight check. |
| `executable_bounded` | The request is replay-safe after a documented clamp to a native runtime ceiling, such as timeout or redirect limits. A stable diagnostic is retained; an adapter may still require acknowledgement before promotion. |
| `blocked_draft` | A structurally valid draft can be saved, but durable review, missing-variable/file, unrecoverable vendor ciphertext, unsupported-auth, or residual-source-logic gates stop replay and launch before transport. Acknowledgement alone never clears an execution gate. |
| `rejected` | No valid draft can be constructed. Examples include malformed structured content that cannot be represented losslessly or an unsafe archive. No runnable script is returned. |

Any DSL validation issue remaining after shared finalization is an importer invariant failure, not a warning attached to a runnable script.

#### Tested adopter dispositions

| Adapter | `executable_exact` | `executable_bounded` | `blocked_draft` | `rejected` |
| --- | --- | --- | --- | --- |
| Sample / raw HTTP / cURL / REST / HAR | Static supported requests; ordered raw/HAR headers; byte-preserved bodies and literal credentials | Source timeout values use the native HTTP ceiling and retain a clamp diagnostic. A HAR's browser cache validators (If-None-Match, If-Modified-Since, If-Range) are left out with a diagnostic, so replay gets the full response, and a recorded 304 is checked as that response; If-Match and If-Unmodified-Since stay | Missing references, unexported HAR request bodies, malformed declared bodies, non-origin raw request targets, malformed captured HTTP versions, or HTTP/2 pseudo-headers that disagree with the request line. Captured HTTP/3 follows `http_version_mode`; missing, `unknown` or non-selectable captured versions (HTTP/1.0, draft HTTP/3 tokens) inherit the script policy with a warning; agreeing pseudo-headers and a Content-Length the capture explains (the exact bytes, another standard form encoding of `postData.params`, or a binary body stored one byte per character) are regenerated by the transport. A gzip or deflate upload, stored decoded or as its compressed bytes (up to 8 MiB each and 64 MiB per HAR decoded), becomes the readable body that replay compresses again (`params.content_encoding`); one stored decoded under another coding replays uncompressed with a warning; a body whose binary bytes were lost stays gated | Malformed input that cannot produce a valid DSL draft |
| Postman | Supported static requests; ordered duplicate headers; collection → folder → request auth; basic, bearer, digest, API key; literal credentials and supported body modes; translated assertion/correlation subset | Not currently emitted by the Postman adapter | NTLM/signing/unknown auth, residual pre-request/test JavaScript, missing/cyclic bindings, or missing multipart files | Malformed input or a request for which no valid DSL draft can be built |
| JMeter HTTP | HTTP samplers, ordered HeaderManager entries, basic/bearer/digest, literal credentials, supported assertions/extractors, mapped control flow, and per-user Counter elements as native counters | Oversized HTTP timeout/redirect settings are clamped to runtime capabilities with stable diagnostics; shared Counters and `__counter(FALSE, ...)` become unique-number blocks (distinct per VUser, not JMeter's global order) | Kerberos/NTLM/negotiate, complex or residual scripting/control behavior, missing bindings, and shared Counters with an increment other than 1; messaging samplers inside an HTTP thread group are review-gated rather than converted | Invalid XML/input that cannot produce a valid draft; non-HTTP samplers keep their existing routes |
| OpenAPI | Supported operations and parameters, literal examples (including auth/credential examples), native digest, and the first fully supported OR security alternative with every scheme in its AND requirement | Not currently source-emitted | Missing base URL/files/variables, conflicting or unsupported security combinations, and ambiguous behavior that affects replay | Malformed OpenAPI document or a document with no constructible operation |
| WSDL | Fully resolved HTTP document/literal operations with preserved SOAP version, action, namespaces, content type, and envelope bytes (including literal WS-Security/credential elements when authored) | Not currently source-emitted | RPC/encoded ambiguity, missing endpoints/binding operations, non-HTTP or undeclared transports, unresolved imports, incomplete input/header/XSD skeletons, or unresolved variable/file bindings | Unsafe WSDL ZIP input, malformed XML, or no viable service/binding/operation |
| k6 | Statically proven string-literal GET, POST, PUT, PATCH, DELETE, HEAD, and OPTIONS calls (including literal auth headers and credentials) | Not currently emitted by the k6 adapter | Dynamic expressions, loops/branches, checks, thresholds, modules, browser behavior, or other residual JavaScript | Syntax/input errors or a call that cannot produce a valid request |
| Safe archive ingress | A validated regular-file archive proceeds to WSDL, DevWeb, or Enterprise Script Archive root selection | — | Unsafe containers are never downgraded to drafts; downstream adapter behavior may still be blocked | Traversal/absolute/drive paths, links/devices, invalid names, depth/case/NFC/separator collisions, entry/size floods, excessive compression ratios, declared-size mismatch, or decompression bombs |

The shared ZIP/TAR reader is bounded and in-memory. WSDL ZIP, DevWeb ZIP, and Enterprise Script Archive ZIP currently use it. Bruno archive ingestion retains its compatibility path until its path, collision, identifier, and receipt-order tests can adopt the shared reader without changing the Bruno contract.

### Support Matrix

`GET /api/v1/scripts/web-api/support-matrix` currently covers:

| Capability | Status | Execution posture |
| --- | --- | --- |
| HTTP/Web request execution | Supported | Executable |
| OpenAPI-assisted REST authoring | Supported | Disposition-dependent: exact supported operations execute; incomplete behavior remains a blocked draft |
| Postman collection import (`postman-authoring`) | Supported | Disposition-dependent: static requests execute; residual pre-request/test scripts and unsupported auth remain blocked drafts |
| SOAP/WSDL-assisted execution | Supported | Disposition-dependent: document/literal operations can execute; RPC/encoded ambiguity remains blocked |
| Java-over-HTTP | Supported | Executable |
| WebSocket | Supported | Executable |
| gRPC | Supported | Executable |
| JMS Solace | Supported | Executable with mock/local validation and controlled broker settings |
| Browser canaries | Supported | Diagnostic canary, not density load |
| DevWeb import | Supported | Review, then executable for mapped constructs |
| HAR/JMeter/Enterprise Script Archive migration | Supported | Disposition-dependent after shared request and archive safety checks |

Browser WebSocket wait and assert actions match a bounded 4 KiB frame prefix.
Exact matching requires a complete frame; regular-expression matches on a
truncated frame are limited to expressions whose result is stable as bytes are
appended. Binary prefixes use base64. When a truncated prefix cuts a UTF-8
character, frames up to 64 KiB are checked in full and a valid text prefix is
retained. Larger frames remain base64-classified at that boundary because the
browser driver does not expose the frame opcode and full validation would be
unbounded. Playwright does not identify the originating document for a socket
frame, so a frame first delivered by a previously observed socket after a
navigation or observation reset can enter the new observation window.

### OpenAPI Import

The OpenAPI importer converts API design documents into HTTP DSL drafts:

- Extracts title, version, servers, and supported operations.
- Supports OpenAPI 3.x and Swagger 2.0 in JSON or YAML form.
- Converts GET, POST, PUT, PATCH, DELETE, HEAD, and OPTIONS operations into request actions; TRACE remains review-only.
- Builds path/query parameter placeholders using `{{data.openapi.<column>}}`.
- Generates an inline CSV seed data source for detected parameters and request-body fields.
- Applies native basic, bearer, digest, API-key, and supported OAuth behavior per operation. It selects the first fully supported OR alternative in source order and applies every scheme in the selected AND requirement deterministically.
- Generates request bodies from examples or simple object schemas.
- Adds status-code assertions from successful response definitions.
- Returns review sections for operations, auth, and data fit.

Conflicting or unsupported security combinations and ambiguous schema behavior produce valid blocked drafts. Customer-grade data and environment-specific values still require author review or runtime binding before replay or promotion.

### WSDL Import

The WSDL importer converts SOAP service metadata into SOAP DSL drafts:

- Extracts service name, target namespace, endpoint address, port types, bindings, and operations.
- Detects SOAP 1.1 versus SOAP 1.2 from the WSDL content.
- Preserves SOAPAction values when present.
- Generates SOAP envelope scaffolds per operation.
- Uses byte-preserving shared XML credential projection for simple element text and attributes.
- Enables SOAP fault handling by default.
- Returns review sections for operations, payload review, and namespace preservation.

Document/literal operations can be exact. RPC/encoded ambiguity and sensitive mixed-content XML are sanitized and durably blocked; complex XSD payload generation remains scaffolded for review. Authors must confirm required elements and replace unresolved placeholders before production replay.

### DevWeb Matrix

`GET /api/v1/scripts/import/devweb/support-matrix` now publishes construct-by-construct coverage:

| Construct | Status |
| --- | --- |
| `load.WebRequest({...}).send()` | Supported and executable |
| `load.thinkTime(seconds)` | Supported and executable |
| `load.WebSocket` open/send/receive/close | Supported and executable when constructor URL is statically resolved |
| `client.invoke(service, method, payload)` | Partial; requires gRPC schema/metadata review |
| `load.action(name, fn)` | Supported as action-name grouping |
| Dynamic JavaScript runtime behavior | Review-only |
| Custom correlation helpers | Partial; use APEX Load guided correlation repair before approval |

### Planning Envelopes

Bruno HTTP requests can be converted into native APEX scripts. The Bruno compatibility runner is retired and excluded from builds. Canonical `bruno_run` scripts cannot execute; re-import the retained source as native HTTP drafts and resolve conversion findings before replay. See [retired integrations](RETIRED_INTEGRATIONS.md).

The Web/API support endpoint mirrors the protocol density envelopes in `docs/ENTERPRISE_FLEET_AND_CAPACITY.md`. These are design/planning targets, not measured benchmark results.

| Protocol | Default envelope |
| --- | ---: |
| HTTP / HTTPS / HTTP/2 | 10,000 VUsers / generator |
| gRPC | 12,000 VUsers / generator |
| Java-over-HTTP | 7,000 VUsers / generator |
| WebSocket | 6,000 VUsers / generator |
| SOAP | 5,000 VUsers / generator |
| JMS / Solace / IBM MQ | 3,000 VUsers / generator |
| Browser canaries | 1-5 VUsers / generator (2 recommended) |

These are conservative planning envelopes unless a deployment publishes local benchmark evidence with hardware, generator profile, script complexity, VUsers, TPS, and archive evidence.

### Diagnostics

The Web/API support endpoint also documents protocol-specific diagnostics:

| Protocol | Diagnostic examples |
| --- | --- |
| HTTP | status, TTFB, TLS/connect, redirects, content checks, network shaping |
| SOAP | operation, SOAPAction, fault code, fault string, fault detail |
| Java-over-HTTP | codec, helper mode, mapping failures, binary result preservation |
| WebSocket | connect latency, send/receive counts, timeout, message size |
| gRPC | service/method, status, metadata, stream message counts |
| JMS | destination, message ID, correlation ID, dead-letter reason, delivery count |
| Browser | client metrics, screenshots, console/network evidence |

Live and archived Java HTTP diagnostics expose **opaque representations**: runtime
input, decoded request, prepared HTTP body, retained response and response base64
bytes, each with its own observed count. Paired ratios divide sums from the same
actions; missing measurements and zero denominators stay unavailable. Compression,
conversion timing and response collection limits remain explicit. These values do
not measure JVM object footprint or Java object serialization. Native panels and
advisory baselines retain their own action populations; distributed source-window
qualification remains open.

### Sample Projects

W1 adds a first-party Web/API sample pack (the first six entries are published by `GET /api/v1/scripts/web-api/support-matrix` under `sample_projects`):

| Sample (`id`) | Path |
| --- | --- |
| E-commerce HTTP checkout (`ecommerce-http`) | `examples/web-api/ecommerce-http.json` |
| SOAP account service (`soap-account-service`) | `examples/web-api/soap-account-service.json` |
| gRPC inventory (`grpc-inventory`) | `examples/web-api/grpc-inventory.json` |
| WebSocket order feed (`websocket-order-feed`) | `examples/web-api/websocket-order-feed.json` |
| JMS order flow (`jms-order-flow`) | `examples/web-api/jms-order-flow.json` |
| Mixed HTTP plus browser canary scenario (`mixed-http-browser-canary`) | `examples/web-api/mixed-http-browser-canary.json` |
| Browser canary plus protocol load release-gate template | `examples/web-api/browser-canary-plus-protocol-load.json` |
| Archive smoke fixture contract | `examples/web-api/archive-smoke-fixtures.json` |

The sample pack is intentionally small and reviewable. It exists to let evaluators see protocol-specific script structure, data-source placeholders, diagnostics hooks, archive-signal expectations, and the browser-canary positioning without reading the codebase first.

### Plan Mapping

| Work item | Status | Evidence |
| --- | --- | --- |
| W1.1 Web/API execution support matrix | Complete | `GET /api/v1/scripts/web-api/support-matrix`, `pkg/api/web_api_support.go` |
| W1.2 OpenAPI import/authoring review | Complete for backend import/review foundation | `POST /api/v1/scripts/import/openapi`, `pkg/convert/openapi` |
| W1.3 WSDL-assisted SOAP authoring | Complete for backend import/review foundation | `POST /api/v1/scripts/import/wsdl`, `pkg/convert/wsdl` |
| W1.4 Benchmark-calibrated density envelopes | Complete for code-owned publication of existing envelopes | Support endpoint plus `docs/ENTERPRISE_FLEET_AND_CAPACITY.md` |
| W1.5 Execution smoke fixtures | Complete for sample pack, archive-signal fixture contract, and import/API tests; live archived-report publication remains benchmark evidence | `examples/web-api`, converter/API tests |
| W1.6 DevWeb construct support matrix | Complete | `GET /api/v1/scripts/import/devweb/support-matrix`, `pkg/convert/devweb/support.go` |
| W1.7 Protocol-specific diagnostics | Complete for code-owned support publication using existing live/archive signals | Support endpoint diagnostics plus protocol archive implementations |
| W1.8 Web/API sample projects | Complete | `examples/web-api/*.json` |

### Native Database Execution (`database`)

Protocol `database` (`pkg/protocol/database`, cataloged in `GET /api/v1/protocol-bundles/support-matrix` under bundle `database`) executes SQL workloads directly from Go VUser goroutines via `database/sql`:

- **Drivers and target governance**: `config.database.driver` accepts `postgres` (bundled `pgx/v5/stdlib`), `sqlite` / `sqlite3` (bundled `modernc.org/sqlite`, restricted to in-memory `:memory:` or `file:...mode=memory` DSNs so scripts cannot open arbitrary generator filesystem paths), and nothing else: shipped builds link only these two drivers. Stored or imported scripts may still carry `mysql`, `odbc`, or `oracle` (database importers preserve the source driver and warn); they load and save, but run creation refuses them with "not included in this build" until the driver is changed to `postgres` or `sqlite`. Outbound DSN hosts are validated against `netpolicy` target-host rules (`protocol.ValidateTargetDSN`), including DSNs resolved from `{{secret.*}}` templates. Oracle 2-Tier thick-client archives remain classified as `external_runner_required`.
- **DSL actions** (7 canonical types; see the [DSL action reference](DSL_ACTION_REFERENCE.md)):
  - `db_query` (aliases `database_query`, `query`, `select`) — executes a SQL query from `target`, `body`, or CLI-local `body_file`, binds positional `params.args`, and serializes bounded rows for JSONPath/regex extractors and assertions.
  - `db_exec` (aliases `database_exec`, `exec`, `execute`, `insert`, `update`, `delete`) — executes DML/DDL without reading rows.
  - `db_procedure` (alias `stored_procedure`) — invokes a stored procedure with positional `params.args`.
  - `db_begin`, `db_commit`, `db_rollback` — manage an explicit per-VUser `sql.Tx` transaction (`config.database.rollback_on_teardown` rolls back uncommitted work on VUser teardown; `config.database.read_only` rejects mutating statements).
  - `db_health` (aliases `database_health`, `ping`) — verifies database connectivity with `PingContext`.
- **Hard runtime bounds**: DSNs are capped at `16 KiB`, SQL text at `1 MiB`, positional bind parameters at `1,024` (`1 MiB` per value, `8 MiB` total), result sets at `100` rows by default (`params.max_rows` / `config.database.max_rows` hard-capped at `1,000` rows and `256` columns), and serialized responses at `8 MiB`.

### Native Network Protocols (`network`)

Protocol `network` (`pkg/protocol/network`, cataloged in `GET /api/v1/protocol-bundles/support-matrix` under bundle `network`) executes standards-based DNS, raw socket, file-transfer, mail, and directory operations directly in Go (proprietary MAPI and Tuxedo archives remain `review_only`):

- **DSL actions** (12 canonical types; see the [DSL action reference](DSL_ACTION_REFERENCE.md)):
  - **Connectivity and DNS**: `network_health` (verifies endpoint reachability) and `dns_query` (alias `dns_lookup`; resolves `A`, `AAAA`, `CNAME`, `MX`, `NS`, or `TXT` records for `target`).
  - **Raw sockets / Winsock**: `tcp_request` (aliases `tcp_send`, `winsock_tcp`) and `udp_request` (aliases `udp_send`, `winsock_udp`) send templated `body` bytes to `target` (`host:port`) and read up to `params.read_bytes` (`0`–`1,048,576` bytes).
  - **FTP control, mail, and LDAP**: `ftp_command`, `ftp_login`, `ftp_noop`, `smtp_send`, `pop3_command`, `imap_command`, `ldap_bind`, and `ldap_search` (`target` base DN, `value` filter, bounded `params.max_entries`).
- **Timeouts, TLS, and target policy**: Both `config.network.timeout_ms` and per-action `params.timeout_ms` default to `30s` and are hard-capped at `1h` (`MaxConfiguredTimeout`). Optional TLS (`config.network.tls`) and `netpolicy` target-host checks apply before dialing.


## Browser execution and mobile emulation

Status: Current

APEX Load supports browser replay and mobile web emulation as diagnostic
canaries alongside higher-density protocol load. Browser VUsers are intentionally
low-concurrency and evidence-rich; they are not a replacement for HTTP/API,
JMS, Kafka, or other high-density protocol groups.

### Current Support

- Browser protocol actions run through Playwright-backed Chromium/WebKit flows.
- Mobile profiles include device viewport, user agent, touch mode, scale, and
  orientation for supported presets such as Pixel, Galaxy, iPhone, and iPad
  profiles.
- `config.browser.client_metrics` enables Core Web Vitals and related page
  timing metrics, including FCP, LCP, CLS, INP, DOM/load timing, long-task
  counts, blocking-resource counts, JS heap, screenshots, HTML, console, and
  network evidence where available. Page-load measures (FCP, LCP, TTFB, DOM/load
  timing, blocking resources) belong to the step that loaded the document: a
  later step in the same document, as in a single-page app such as Salesforce
  Lightning, is marked `same_document` and reports its own CLS, INP, long tasks
  and resources instead, and summaries average the load measures over
  `document_loads`. A step that sends Salesforce Aura requests records their
  actions in `protocol_evidence.aura_actions` (names, the request's time, batch
  size, bytes and response state; never parameters or results), and the run
  report rolls them up by transaction. When a run has both browser observers
  and HTTP groups, it freezes each HTTP group's Aura requests (POSTs to an
  `/aura` endpoint, the actions their bodies name, keyed by action name) at
  start, and the run report's **Aura parity** section compares, per LR-style
  transaction, the median calls per transaction instance (one VUser's pass in
  one iteration) of each Aura action in the browsers and in the HTTP scripts,
  with each side's requests, actions per request and response bytes per
  request (HTML, PDF, CSV, the dashboard and the archive report's
  `aura_parity`). An action whose counts differ by more than one call is
  flagged; calibrate that threshold on a real journey. Two HTTP requests with
  the same name and different actions cannot be told apart and are left out,
  as is a request whose body is not a readable Aura message (for example a
  template outside a JSON string).
- `config.browser.session` gives each browser observer its own user for its
  whole life. `identities` lists one entry per observer
  (`{"username": ..., "storage_state": "{{secret.NAME}}", "password":
  "{{secret.NAME}}"}`); the observer with logical ordinal n (the dense
  ordinal unique parameters use, disjoint across groups and generators) runs as
  identity n, and a run with more observers than identities fails before it
  starts. `strategy: storage_state_pool` seeds each observer's browser with its
  identity's storage state (exported from the Recording Agent; replaces
  `config.browser.storage_state`). `strategy: salesforce_jwt` signs each
  observer's browser in as its identity's username with no password or MFA
  prompt: `jwt` names the connected app's https `login_url`
  (https://login.salesforce.com, https://test.salesforce.com or the My
  Domain URL), its consumer key `client_id` (literal or a whole
  `{{secret.NAME}}`), the `{{secret.NAME}}` holding the PEM RSA
  `private_key` whose certificate the app holds, an optional `audience`
  (https://login.salesforce.com, or test.salesforce.com for a sandbox, when
  `login_url` is a My Domain URL) and the `start_url` path the bridge lands on
  (default `/lightning/page/home`). For each new browser context the
  generator mints an access token with the OAuth 2.0 JWT bearer flow (reused
  for up to five minutes, and minted again when the bridge rejects it), asks
  the token's instance for a one-time frontdoor URL
  (`POST /services/oauth2/singleaccess` with `redirect_uri` set to
  `start_url`; confirm the endpoint and the scopes it needs in the org, D2),
  opens it in a throwaway context (no evidence capture; images, media, fonts
  and stylesheets skipped) until its document loads, and seeds the
  observer's context with the cookies it leaves. The token and frontdoor
  requests use the generator's own network path (`HTTPS_PROXY`), not
  `config.browser.proxy`. The app needs its users pre-authorized; neither
  the token nor the frontdoor URL reaches run evidence or errors. `strategy: login_steps` signs in with the
  script's own steps: each observer's copy of the script spells
  `{{identity.username}}` as its username and `{{identity.password}}` as its
  identity's own `{{secret.NAME}}` reference. Identity secrets are named in the
  script, so they are resolved, sent to generators and redacted (storage-state
  cookie values included) like every other project secret. Verify runs as the
  first identity. Each observer's first step names its identity in
  `protocol_evidence.browser_identity` (position and username, never a secret).
  Session scripts take frozen populations, like unique parameters: closed
  workload, per-VUser init, no mid-run rescaling. They run only on generators
  that advertise `browser_session_identities_v1` (and
  `browser_salesforce_jwt_v1` for `salesforce_jwt`), so an older generator
  is never chosen to run observers as nobody. A `storage_state_pool` or
  `salesforce_jwt` session's `preflight_url` (a literal path starting with `/`, which the base
  URL prefixes, or an absolute http(s) URL) is opened by every observer before
  the run starts, eight at a time, each within 30 seconds and all within 60
  seconds per generator, recording no HAR: a local run checks while it
  initializes, a distributed one when each generator stages its assignment
  (the controller allows the time), and traffic-free capacity preparation
  checks none. Observers sent to Salesforce sign-in, unable to sign in or open
  the page
  (with the cause), or not checked in time fail the run before ramp-up, named
  by position and username (at most ten listed). `start_gap_ms` (0 to 600000) starts observer n no earlier than
  n-1 gaps after the run starts, by logical ordinal across all generators, to
  stay under the target's sign-in limits. During the run, an observer step
  that lands on Salesforce sign-in or identity verification, or whose Aura
  requests come back `aura:invalidSession`, fails as `session_lost: observer N
  (username) ...` (error class `session_lost`, drawn as **Observer session
  lost** in the error charts) and ends that iteration whatever its
  continue-on-error setting. A `salesforce_jwt` observer then signs in again
  at its next iteration, in a new browser context (one that cannot stops, as
  a failed iteration reset does); a `storage_state_pool` observer keeps its
  context, since its exported state cannot renew; a renewed observer runs init
  again before its next iteration. A `storage_state_pool` or `salesforce_jwt`
  observer, in a run or in Verify, skips a recorded sign-in: the top-level init
  steps tagged `metadata.salesforce_auth`, and a transaction marked around only
  them, do not run (the script keeps them), and an init navigation to a
  Salesforce sign-in page opens the page the recording reached after signing
  in (the next step's recorded page) instead. An iteration that signs in
  itself (its actions spell `{{identity.*}}`) reaches the sign-in page on
  purpose, so only a rejected Aura session counts as lost there. The launch review warns
  (`observer_identity_overlap`) when an observer's username also appears in
  another group's list parameters or CSV/DAT data sources (the first 8 MiB of
  each; data pools are not read), or in a second observer group: observers
  sharing users with the load share their sessions and record locks.
- A browser session that keeps its context across iterations runs its first
  iteration in each context cold and the rest warm; clearing cookies but
  keeping the cache leaves them warm. The engine tags each such iteration's
  results with property `browser_iteration` (`cold` or `warm`); a session that
  starts every iteration with a fresh context or cleared cache is not tagged.
  SLAs judge warm iterations unless a transaction rule's `iterations` says
  otherwise, and the run report's Browser Metrics section shows each
  transaction's cold and warm times side by side. `browser_iteration` is
  reserved: property analytics cannot use it.
- `config.browser.ept_calibration: true` (for qualification runs, not load)
  opens Lightning URLs with `eptVisible=1`, which shows Salesforce's
  Experienced Page Time counter on the page, and reads the counter from the
  page's text after each passed step. A step after which the reading changed
  reports it in `protocol_evidence.salesforce_ept` (`{"ms": n}`); an unchanged
  counter still shows an earlier page's time and is not reported. The run
  report's Browser Metrics section sets each step's readings beside the same
  steps' own times (HTML, PDF, CSV and the dashboard). Salesforce documents no
  API for the counter, so confirm the reading in the org before relying on it;
  reloads and new tabs fold framework startup into EPT. The counter is read
  when the step's own wait ends: a step that ends before Lightning finishes
  the page has its reading credited to the next step, so give each in-app
  step a wait that covers the page settling.
- Each browser session compares its browser's major version with the one the
  bundled Playwright driver was tested with (its `browsers.json`) and, for a
  recorded script, with the one it was recorded in (the recording keeps it in
  `metadata.import.preserved.recording_environment.browser_version`). A
  mismatch is reported once per session, in the first step's
  `protocol_evidence.browser_version_skew` with warning code
  `browser_version_skew` or `browser_recording_version_skew`, and the run
  report's Browser Metrics section lists each mismatch.
  `APEXLOAD_BROWSER_VERSION_SKEW=fail` fails a session whose browser does not
  match the driver's instead. The controller image and the
  `apexload-browser-generator` image for observer pools run Playwright's own
  Chromium and so match; the default Alpine generator image drives Alpine's
  Chromium, which can differ (see the deployments guide).
- Chromium runs with client metrics enabled also capture browser-process CPU
  and RSS memory through CDP process information plus OS lookup. WebKit process
  attribution remains limited to metrics Playwright exposes reliably.
- Live metrics expose browser and browser-by-device summaries. Archives retain
  per-action browser evidence and report browser-by-engine, platform, and device
  rollups.
- Goal-oriented runs can use browser observer canaries for Web Vitals while
  keeping those canary groups pinned during scaling.

### Operating Model

- Pair a small browser canary group with larger HTTP/API or messaging groups.
- Use browser diagnostics for user-experience evidence: screenshots, DOM,
  console logs, network entries, Web Vitals, and selector/wait repair guidance.
- Keep browser density conservative until local benchmark evidence supports a
  higher envelope.
- Treat mobile emulation as web UX simulation, not native mobile app automation.

### Browser DSL Quick Reference

Protocol `browser`; a mobile example sets `config.browser` to
`{"engine": "webkit", "device_profile": "iphone_15_pro", "touch_mode": true,
"orientation": "portrait", "client_metrics": true, "slow_mo_ms": 50,
"viewport": {"width": 393, "height": 852}}`.

- Actions: `browser_navigate`, `browser_click`, `browser_fill` (`value` = text),
  `browser_select` (`value` = option value, text, or label), `browser_wait`,
  `browser_screenshot`, `browser_tap`, `browser_long_press`
  (`params.duration_ms`), and `browser_swipe` (`params.direction` of `left`,
  `right`, `up`, `down`; `params.distance` in positive pixels).
- Engines and presets: `chromium` supports `desktop_1080p`, `galaxy_s24`,
  `pixel_8`; `webkit` supports `ipad_air`, `iphone_15_pro`, `iphone_se` and
  requires Playwright WebKit assets on the controller host.
- Config keys: `config.browser.engine`, `device_profile`, `touch_mode`,
  `orientation` (`portrait`/`landscape`), `client_metrics`, `quic`
  (`auto`, the default, lets the engine use HTTP/3 when a site advertises it;
  `off` launches Chromium or Firefox with HTTP/3 disabled; WebKit supports
  only `auto`).
- With document evidence capture on (`config.browser.capture_document_metrics:
  true`), native request evidence (version 4) records each resource's
  negotiated protocol (`h1`, `h2`, `h3`) or why it is unknown: Chromium from
  CDP, WebKit from Resource Timing `nextHopProtocol` (same-origin or
  Timing-Allow-Origin only). Cached and service-worker responses never claim
  a protocol. Without that opt-in, and on Firefox, whose requests document
  evidence does not associate, resources keep version 2 evidence and no
  protocol is recorded.
- Summary metrics: `avg_fcp_ms`, `avg_lcp_ms`, `avg_cls_score`, `avg_inp_ms`,
  `avg_blocking_resources`, `avg_long_task_count`, `avg_js_heap_used_mb`; Chromium
  with `client_metrics` also reports `browser_process_cpu_pct` /
  `browser_process_mem_mb` per transaction and `avg_browser_process_cpu_pct` /
  `avg_browser_process_mem_mb` on summaries.
- Live and archived summaries appear under `metrics.browser` and
  `metrics.browser_by_device`. Evidence bundles download from
  `/api/v1/tests/{id}/archive/browser-diagnostics` (`browser_diagnostics.json`
  plus screenshot and HTML artifacts when available).
- Java-over-HTTP reuses the HTTP transport with the `java_serialized_object_base64`
  codec; sample imports are limited to raw HTTP and cURL bodies that already
  contain base64-encoded serialized Java bytes.

### Browser Engines, Scoring Eligibility, and DSL Action Catalog

- **Supported engines (`config.browser.engine`)**: `"chromium"` (default), `"chrome"` (launches an installed Google Chrome channel under the `chromium` engine family), `"webkit"`, and `"firefox"`. `"chromium"` and `"firefox"` support `config.browser.quic` values `"auto"` (default) and `"off"`; `"webkit"` supports `"auto"` only.
- **Browser intelligence scoring eligibility**: Scored browser intelligence policies (`browser_policy` / `browser_score.v1`; see [browser intelligence workflows](guides/BROWSER_INTELLIGENCE_WORKFLOWS.md)) admit only `"chromium"` and `"webkit"` in `applicability.engines` (`"chrome"` normalizes to `"chromium"`, while `"firefox"` is ineligible). Core Web Vitals (`lcp`, `cls`, `inp`), CDP loader-bound resource/protocol attribution, and browser-process CPU/RSS metrics require the `"chromium"` engine family, so CWV-scored policies require `chromium`.
- **Complete `browser` DSL action catalog** (25 action types; element steps accept inline `target`/`selector` or repository-bound `object_ref` — see the [DSL action reference](DSL_ACTION_REFERENCE.md)):
  - **Navigation, windows, frames, and dialogs**: `browser_navigate`, `browser_back`, `browser_forward`, `browser_reload`, `browser_open_window`, `browser_switch_frame`, `browser_switch_window`, `browser_close_window`, `browser_handle_dialog`.
  - **DOM interaction and file transfers**: `browser_click`, `browser_dblclick`, `browser_hover`, `browser_check`, `browser_fill` (`fill` or per-character `type` mode), `browser_select`, `browser_press_key`, `browser_scroll`, `browser_drag_and_drop`, `browser_set_files`, `browser_download`.
  - **Mobile touch and context**: `browser_tap`, `browser_long_press`, `browser_swipe`, `browser_set_geolocation`.
  - **Synchronization, WebSocket observation, and diagnostics**: `browser_wait`, `browser_wait_response`, `browser_ws_wait`, `browser_ws_assert`, `browser_screenshot`, `browser_evaluate_js`.

### Mobile Device Observer (Appium)

Protocol `appium` (`pkg/protocol/appium`) drives one real mobile device or simulator/emulator per VUser through an Appium server's W3C WebDriver HTTP API to observe native iOS/Android UX latency while HTTP/API groups generate backend load:

- **Session configuration (`config.appium`)**: Requires `server_url` (`http://` or `https://`, validated against `netpolicy` target-host rules) and `capabilities.platformName` (`"iOS"` or `"Android"`, alongside app/device capabilities). `session_timeout_ms` defaults to `3` minutes and `element_timeout_ms` defaults to `15` seconds; both are capped at `10` minutes (`600,000` ms). Each VUser opens one WebDriver session at `init` and closes it at `teardown`.
- **DSL actions** (8 canonical types; see the [DSL action reference](DSL_ACTION_REFERENCE.md)):
  - `appium_tap` — waits for `target` and taps it.
  - `appium_type` — waits for `target`, optionally clears it (`params.clear: true`), and enters templated `value`.
  - `appium_wait` — waits until `target` is visible (and optionally contains `params.text`), recording the matched element text as the step response.
  - `appium_activate_app` and `appium_terminate_app` — foreground/launch or close `params.bundle_id` (iOS bundle ID or Android package).
  - `appium_launch_app` — measures a cold or warm launch (`params.mode`, required) of `params.bundle_id` (default: the session's `appium:appPackage` / `appium:bundleId`), timed until `target` (with `params.using`) is found; see **App launch timing** below.
  - `appium_execute` — invokes an Appium mobile command (`params.script`, such as `mobile: swipe` or `mobile: scroll`, with object `params.args`).
  - `appium_screenshot` — captures a device screenshot into step evidence.
- **Locator strategies (`params.using`)**: Defaults to `accessibility id`; also accepts `id`, `name`, `xpath`, `class name`, `-ios predicate string`, `-ios class chain`, and `-android uiautomator`.
- **Device provider (`config.appium.provider.name`)**: where the device lives (`pkg/deviceprovider`). `generic`, the default, opens the session with the server URL and capabilities as written; `local` does the same for a lab device, emulator or simulator the lab owner runs beside the generator (APEX starts neither Appium nor the emulator) and marks the session local. ASCII case and surrounding ASCII space in the name are ignored (a name with a non-ASCII character is unknown); an unknown name fails validation. A script that sets a provider requires a generator advertising `device_observer_v1`. Whatever the provider, the session's first step carries a device session record (`protocol_evidence.device_observer`: provider, model, manufacturer, platform, OS version, screen, read from the capabilities the server answered with, with nothing missing guessed and no device serial kept; the model comes only from `deviceModel`, and `deviceName` is never read because drivers often set it to the serial or a personal name, so a server that reports no `deviceModel` leaves the model out). The record's device label, which keys per-device results, is model, platform and OS version, then a short device tag (`device_tag`) when the server answered with a udid, such as `Pixel 8 · Android 16 · 3fa9c1` or `iOS 18.2 · 3fa9c1`, so two devices of one model and OS version (two emulators of one image, two phones of one model) stay apart and a session renewal onto a sibling device is reported (`device` stands in when the server reports neither model, platform nor OS version). The tag is the first 6 hex characters of a SHA-256 over a fixed prefix and the device's udid: the `deviceUDID` the server resolved, else the `udid` it echoed, a blank or `auto` value naming no device. The udid itself is never kept, and a long udid cannot be recovered from its tag, but a udid from a small, predictable set (an emulator serial such as `emulator-5554`, a wireless adb address such as `192.168.1.20:5555`) can be guessed by hashing the candidates. Two devices can rarely share a tag. An emulator serial is unique only on its own host, so the first emulator on every Appium host gets the same tag; a wireless adb serial changes port when the device reconnects, and its tag changes with it. The record is sent again after a session renewal lands on a different device. The run report lists each Appium VUser's latest record as `device_sessions` (at most 256); `device_sessions_omitted` counts the VUsers past those 256 plus `device_sessions_stale` (see device metrics below).
- **Observer role**: an Appium group may set `role: observer` (alias `canary`), like a browser group. Observer groups are pinned during goal-based scaling, run at their own size along the timing of the dashboard's stepped-ramp and closed-VUser models (winding down with a ramp-down), and capped at 20 VUsers (a browser observer at 5). A traffic profile resizes every group it maps, observers included; launch preflight warns (`observer_group_profile_mapped`) when it maps an observer. A group with no role stays a load group; launch preflight warns (`appium_load_group_resizable`) when goal scaling or a traffic profile could resize it.
- **Device list (`config.appium.devices`)**: up to 20 entries (`name`, `platform_version`, `udid`, `group`), one VUser per entry, whatever the group's role (`pkg/deviceprovider/{devices,device_plan,availability,availability_clouds}.go`, `pkg/engine/{device_binding,device_group,device_hub_preflight}.go`, `pkg/api/{device_groups,device_availability,device_group_run}.go`); the user guide's [Several devices in one group](APPLICATION_USER_GUIDE.md#several-devices-in-one-group) section describes its use. `generic` and `local` take the first three and send them as `appium:deviceName`, `appium:platformVersion` and `appium:udid`; `browserstack` takes `name` and `platform_version`; `kobiton` takes all four. A field the provider cannot use, an entry with none, a udid `auto`, a repeated udid, a reference other than `{{secret.NAME}}`, a `control_parallel` step, a `udid`, `deviceName`, `device` or `avd` capability (bare, prefixed, or inside `appium:options`, `bstack:options` or another cloud's options map), an entry without a udid in a `local` Android list of two or more, and a provider option `device` fail validation, except that `browserstack` takes a shared `deviceName` or `device` while an entry has no `name`, and refuses an entry when neither gives one; a platform version or a Kobiton device group written there is the default of entries that set none. **Count**: the group's VUsers equal the list's length; an omitted count becomes it, another count is refused, and a scenario stores 0 and follows its script. The VUser at place n of its group, over all generators, opens entry n for its whole life, renewals included. A list needs a closed workload, no stages of its own and `at_runtime` initialization; load-shape stages of an observer group are dropped with the finding `device_list_stages_dropped`. A traffic profile, a capacity sweep or a target TPS that would size the group is refused, at creation and live. **Availability check**: the controller asks the bound cloud once per account after app uploads and before any generator is staged (60 s in total, a busy Kobiton device again for up to 20 s), and again when a prepared run starts (20 s, once). The answer is kept as `groups[].device_availability` (`state` `available`, `unavailable`, `not_known` or `not_checked`, with `devices` in list order and `notes`); only `unavailable` fails the run. `generic` and `local` have no checker: `not_checked`. [Device provider capabilities](guides/DEVICE_PROVIDER_CAPABILITIES.md#checking-a-device-list-before-a-run) has the rules per cloud. **Hub check**: each generator sends one `GET /status` per server without credentials, at most 10 s; a server it cannot reach, or HTTP 5xx, twice fails the assignment, any other answer passes. **Start**: sessions open side by side after the start barrier, at their ramp times and outside the initial ramp, inside the run's duration. A failed open ends its own VUser and writes a failed "Device session" row whose `protocol_evidence.device_selector` holds `index`, `count`, `platform_version` and, on a cloud, `name`. When every group has a list and none opened a session, a run that would complete ends `FAILED` (`no device session could be opened`), a graceful stop included; beside a load group it completes and the archive names the group in `unopened_device_groups`. `device_warnings` says how many devices of a group never opened and how many iterations of a fixed count that leaves out. A generator that did not report its count (`GroupMetric.devices_opened`) leaves the outcome alone. **Rendezvous**: a local one waits for at most the devices that have not failed; a `distributed_group` one keeps its frozen count and times out. **Labels**: `device_index` and `device_count` join the session record, and a device whose server reported no udid, or an emulator's serial (`device_emulator`), gets the label suffix ` · #n` when the list has more than one entry. **One phone twice**: off the clouds, a session that reports the udid another VUser of the group holds in the same process is deleted and fails (`pkg/deviceprovider/open_devices.go`), unless both VUsers are renewing a lost session, when they trade devices; `generic` does not compare emulator serials. **Privacy**: a listed udid, and off the clouds a listed name, is replaced by `[REDACTED:<tag>]` in runtime settings of runs, provenance, the AI context, the audit and in what the Appium server answers (the udids of the run's other groups in the same process and those the group's sessions reported included); the script, its exports and library bundles keep it, and so do `appium_execute` results, app text in the device log and a `udid` capability. `apexctl` without a controller opens the devices one after another and fails when one does not open. **Generator loss**: the VUsers cannot move, so losing a generator that runs one fails the run (launch warning `device_group_generator_loss` when loss is tolerated). A script with a list requires generator feature `device_matrix_v1`. The cloud paths are tested against fake servers only, and lists have not been run on iOS.
- **Settle timing (`config.appium.timing`)**: a step's `Duration` is its perceived time (`ui_ms`): from the command's send to the first observation of the settled screen, less the Appium server round trip (`hub_rtt_ms`, the median of three `/status` calls at `init` and at each iteration's start; floored at 0 with warning `appium_hub_rtt_exceeds_ui`; `hub_correction: false` keeps it). `settle` modes: `ready` polls `params.ready` (with `params.ready_using`) until it is found; `stable` reads the screen (`probe`: `source`, the default, or `screenshot`) once before the command (with the step's element found, off the timed path) and after it until the screen has differed from that read and then stayed the same for `stable_ms` (default 500, at most 60,000), timing the first read of the final screen; a screen that never leaves the pre-command read within the step's wait fails the step as `timeout` (a backend slower than the wait must not read as the command's time; a step that changes nothing on screen needs `params.settle: none`); the pre-command read is taken with the idle wait on and again before each command attempt the screen refused; a page source showing a spinner (an `XCUIElementTypeActivityIndicator` with `visible="true"` that has not stopped, so whose `value` is not "0" and whose `value` or `label` is not "Progress halted", or an `android.widget.ProgressBar` with `displayed="true"` whose `text` value is not above 0, as UiAutomator2 reports a spinner) is a loading screen, never the settled one, though it does leave the old screen: a spinner followed by the same screen is a successful step timed to that screen's return, whether it was a refresh, a failed request or a background indicator (`params.ready` tells them apart); a bar showing a level (Settings' storage bar at `46.0`, Compose bars from 0 to 1) is screen content, so a bar that pauses mid-load for the stable window settles the step, and a bar with no `text` attribute (a driver other than UiAutomator2) is ignored; a step whose screen is still loading when its wait runs out fails saying so; a stable settle's wait is at least the stable window plus one second, whatever the step's `params.timeout_ms`; a screenshot probe sees anything that moves on its own (a caret, the status-bar clock) as a change, and a spinner as one too; a ready element already on the old screen is found at once (on XCUITest the step is not timed, see below), so `params.ready` should name one only the next screen has; a read that fails without ending the session is read again until the wait runs out; `none` keeps the whole step. `auto`, the default, settles `appium_tap` (`ready` when `params.ready` is set, otherwise `stable`) and `appium_activate_app` only when it sets `params.ready` (an app already in front, or a task that brings back a screen already up, changes nothing on screen; seen on a real emulator), and leaves `appium_type` and `appium_execute` at `none` unless they set `params.ready` (then `ready`), and `appium_wait`, `appium_screenshot` and `appium_terminate_app` at `none`; `params.settle` overrides it on `appium_tap`, `appium_type`, `appium_activate_app` and `appium_execute`. The rest of the step (finding the element, confirming the screen) is `ExcludedTime`, which the engine leaves out of transaction spans as it does a quota wait. A step that does not settle in its element timeout fails as `timeout` and is marked `NotRetryable`, so a `retry_on: ["timeout"]` policy does not send the tap again. A debug replay excludes the same overhead from its transactions. Only choosing the `appium` protocol in the dashboard's script editor sets `config.run_logic.auto_transactions: "per_action"` (and only when the script had no mode); a script created through the API, an import, AI authoring or `apexctl` must set `"auto_transactions": "per_action"` itself to get a transaction per step, otherwise its transactions are the iteration and any explicit ones, and no step's perceived time is judged on its own. Device steps inside a `parallel` block are not supported for this: their overhead stays in the parent transaction, which is not marked a transition. `device_transition` is reserved in `property_analytics`, admitted as a joint-evidence category, and, like the browser iteration tag, does not count toward the four promoted dimensions in archives. A step marked `NotRetryable` is not retried by any retry policy, with or without `retry_on`. Evidence `protocol_evidence.device_step` carries `settle`, `ui_ms`, `command_ms`, `ui_resolution_ms`, `hub_rtt_ms` and `probe`, and `baseline_unavailable: true` on a stable step whose pre-command screen read failed twice (a failed read is tried once more after 50 ms): the check that the screen left the old one was skipped, so the step may have settled on the old screen and its `ui_ms` is unverified. Action rows and per-action transactions of a step timed to its next screen whose command reached the device, and explicit transactions containing exactly one such step, carry the dimension `device_transition: true` (`protocol.DeviceTransitionSingle`); an explicit transaction containing two or more carries `device_transition: multiple` (`protocol.DeviceTransitionMultiple`, counted per open transaction in `Result.DeviceTransitions`), and one containing any step whose screen was already there before its command carries `device_transition: not_timed`, whatever else it contains; the iteration row never carries the dimension. Both are set even when a run's publication of extraction dimensions is withheld. Such a step is one that settled, or a missed transition, whose command the server carried out (or did not answer) but whose screen did not settle in its wait. A step that failed before its command was sent (its element never found, or the connection to the server never made), whose command the server answered with an error, or that the run stopped during its command or its settle is not marked. A step whose command was sent but got no answer (the connection dropped, or no answer came in time) may have been carried out, so it is not retried (`retry_on` `timeout` or `network` does not send the tap again). On a UiAutomator2 session the driver's `waitForIdleTimeout` is set to 0 just before a settled step's command (off the timed path) and restored after its settle: left on, it added its quiet period to every step (measured on an Android 16 emulator, a screen ready at about 430 ms read as about 1,250 ms). **XCUITest** differs: (1) its `waitForIdleTimeout` and `animationCoolOffTimeout` (seconds; 10 and 2 by default) are set to 0 around a timed command, app launches included, and written back as the server answered them; after a write that got no answer 0 is written first, because Appium skips a write of the value its own copy holds, and then the original values, also when the 0 got no answer. When switching them off failed but may have been carried out, they are put back once in the same way, and the next timed step tries again if that worked. When they could not be switched off, or the step has no settle, the step carries `idle_wait_included: true` and the warning code `appium_idle_wait_included`, and its last command counts as unanswered after 30 s of silence instead of 11 s; when they could not be switched off, the step's wait runs to at least 4 s (`ready`) or `stable_ms` plus 4 s (`stable`) after the command's answer. (2) A stable settle never ends on the pre-command screen, also when another screen showed in between, unless a loading indicator did (with the `screenshot` probe the driver is asked for a turning one after each screenshot that differs from the pre-command one, until it finds one); otherwise the step fails as `timeout` with "the screen is the same as before the tap". (3) The `source` probe reads `mobile: source` without the attributes `visible` and `accessible`, which are slow to compute; an indicator in it is looked up on screen and, before the step settles, checked with one read that has `visible`. A server that refuses the short read gets plain page source for the whole session, and its stable steps carry `screen_read: "full"`. (4) A `ready` step other than `appium_launch_app` looks for its element before the command, off the timed path, and when it is there again 500 ms later, as a screen sliding away still has its elements. Only an answered "no such element" counts as missing: a look that failed otherwise is repeated once after 50 ms, and when that fails too the step is timed only if a look after the command is answered that the element is missing; if none is, it is recorded as found by both looks, with `ready_check_unavailable: true`. Found by both looks, the step passes with `ready_before_tap: true` and no `ui_ms` or `ui_resolution_ms`, its `Duration` is the command's own time, and its rows carry `device_transition: not_timed` (`protocol.DeviceTransitionNotTimed`). This includes `appium_activate_app` with `params.ready` on an app already in front. (5) `ui_resolution_ms` of a screen the first look finds counts from the command's send and is never more than `ui_ms`; a `ready` step found then carries `ready_at_first_look: true`. A look that failed with an error counts as no look here: it does not show that the element was missing. The time a tap itself takes (about 0.4 to 0.5 s on a simulator with the waits off) stays in `ui_ms`. The figures were measured on an iPad simulator only; `scripts/ios-fixture-app` is the app to check it with. A script with any `appium_tap` step (settled by default), any `config.appium.timing` key, or any `params.settle`, `params.ready` or `params.ready_using` requires `device_timing_v1`, so a run never mixes generators timing steps as commands with generators timing them as screens. `TestRealAppiumSettleOnSettingsNavigation` checks on a real Android emulator that perceived time moves less than its resolution under 200 ms of added server latency, while command time grows by about the added latency.
- **Device clouds (`config.appium.provider.options`)**: `browserstack` and `kobiton` (`pkg/deviceprovider/{browserstack,kobiton,cloud,evidence_client}.go`) are written from the clouds' public documentation and tested against fake servers only; [Device provider capabilities](guides/DEVICE_PROVIDER_CAPABILITIES.md) lists what each documents and what a live account must confirm. The options become capabilities (`bstack:options`, or `appium:`/`kobiton:` capabilities) unless the script wrote the same one, bare, prefixed or inside `appium:options`; an unknown option or a wrong type fails validation. `server_url` must be https on the cloud's own hub host with credentials as user info. Once a session opens, the cloud's API is asked (at most 5 s, not counted in any step) for the device model and OS version the session did not report, and for BrowserStack's dashboard link, kept without its query. With `evidence.video` on, the cloud's own recordings are downloaded once the virtual user's last session was closed, outside the teardown's deadline (`APEXLOAD_TEARDOWN_TIMEOUT`): the virtual user is retired and the run ends and is measured without the wait; the archive's owner waits for it before closing the archive (a generator in its `FINALIZING` phase, a local run after its end time was taken). The wait takes at most 2 minutes for all of a virtual user's sessions together, parallel branches included (`not_ready`), with at most 1,024 waits at once per generator or controller process. A graceful stop leaves it 5 s and a hard stop or a generator's shutdown none (`run_stopped`); a controller failover meanwhile ends it too (`run_stopped`), so the new controller gets the outcome in time; the generator's pod capacity claim is held until the archive is closed; a stop that comes after the load ended does not change a completed run's outcome, and the run's stop time does not apply any more. A recording over the segment limit is `too_large`. A script or option that turns the cloud's recording off (`bstack:options.video`, `kobiton:privateMode`) beside `evidence.video` fails validation. `{{secret.NAME}}` is the only reference an option may hold. The credentials go to the cloud's API host only; a link must be https on a public address, redirects included, and inside a governed run's target policy. Provider metrics, device logs, crash logs and network captures are not fetched. A script that names a cloud or sets an option requires generator feature `device_cloud_v1`.
- **App build (`config.appium.app`)**: `ref` (`bs://…`, `kobiton-store:<id>`, `kobiton-store:v<version id>`, or for `generic`/`local` a path or URL the Appium server can read) becomes `appium:app` unless the capabilities already name an app, which wins; `file` is an uploaded `.apk` or `.ipa` (`file_name`, `storage_ref`, `sha256`, `size_bytes`, at most 256 MiB, from `POST /api/v1/scripts/import/{id}/device-app/upload`) and is valid only with a provider that takes uploads (`browserstack`, `kobiton`), without `ref` and without an app in the capabilities. `id` is the default app of `appium_launch_app` and of crash detection after the step's and the capabilities' own; `version` and `build` are what the script declares (plain text, at most 64 characters, no `{{...}}`). A script that sets `app` requires a generator advertising `device_app_v1`. **Upload**: the controller sends the file while it prepares the run (`pkg/api/device_app_upload.go`, `pkg/deviceprovider/app_upload.go`), after admission and before a generator is assigned, once per provider account and file. It checks the size and SHA-256 as the file streams, keeps the reference on the run's groups (`groups[].device_app`), and gives the engine or the generators the script with that reference in place of the file. A later start of the same run, a controller that takes the run over, and an evacuation reuse the reference; a re-run is a new run and uploads again. A failed upload fails the run's preparation; a stop cancels it. **Runs with a shakeout** (`pkg/api/device_app_run_upload.go`): the shakeout opens sessions, so the run stays `PENDING` (reason `waiting for the app upload: …`, start authorization kept) while a goroutine of the leading controller uploads, at most four runs at once; the queue passes over it, no capacity or slot is held, and with scale-out the primary uploads before it grants the run. The reference is saved under the execution fence, then the queue runs again. A stop, abort, delete, passed `stop_at`, shutdown or lost lease cancels the upload, and a new leader starts it again; an edit that names another file or account uploads that one. A failed upload puts the run in `SHAKEOUT_REVIEW` without a retry. **Replay, debug and editor calibration** (`pkg/api/device_app_shared_upload.go`) share the uploads of one controller process: one at a time per provider, account, project and SHA-256, the reference kept for an hour, at most 64 of them; each caller's project must hold the file itself. The upload goes on when a caller's time runs out, and is canceled when its last caller cancels. A replay or calibration waits two minutes, then answers 503 with `Retry-After`; its own time limit starts after the upload. The run's kept reference (`groups[].device_app`) also stores a keyed digest of the account's user name, unique to the installation and not shown by the API, so another account or provider gets its own upload. **Build identity**: the session record carries `app_id`, `app_version`, `app_build` and `app_source`, first hit wins: `provider` (BrowserStack's session details; Kobiton documents none), `device` (Android with the `local` provider: `dumpsys package` through the shell feature the CPU metric uses), `declared`, `unknown`. The run archive's provenance lists each distinct build in `device_apps` (the declared part is frozen at Start; the versions the sessions reported and the uploaded reference are added when the run is finalized), with URL references cut to scheme, host and path, and paths to their file name. A URL with an `@` after its host is shown as `https://(hidden)` when that `@` could end a credential; a scope in the path (`/@scope/`) behind a plain host name (dotted, no port or user info) is shown. Each VUser keeps up to eight distinct builds over its sessions; `device_apps_incomplete` says that some were left out, there or with the sessions past the archive's 256 rows. An app named in the capabilities is part of the test setup, so two builds named there cannot be compared with a baseline; name them in `config.appium.app`.
- **Device metrics (`config.appium.metrics`)**: `pkg/protocol/appium` samples the app and device between steps (`metrics.go`, `metric_sources.go`). `enabled` defaults to on for any provider but `generic`; `interval_ms` defaults to `5000`, from `1000` to `600000` (the validator rejects values outside; the protocol raises a smaller one to 1000); a script that would sample (`enabled: true`, or unset with a non-generic provider) requires generator feature `device_metrics_v1`; `enabled: false` does not. Each metric (`protocol.DeviceMetricNames`: `cpu_pct`, `mem_pss_mb`, `battery_pct`, `battery_temp_c`, `net_rx_bytes`, `net_tx_bytes`, `janky_frames_pct`, `frame_p90_ms`; units: `cpu_pct` is the app's share of the whole device in percent, 100 = every core busy, not one core, so an app keeping one of four cores busy reads 25; `mem_pss_mb` is MiB, dumpsys's KiB / 1024) has an ordered source list, probed once when a session opens (and again after a renewal); the first that works is kept and the device session record's `metric_sources` names it with its scope (`app` or `device`), or gives the reasons none worked. Android sources: `mobile: getPerformanceData` `memoryinfo` (`totalPss`, app), then `mobile: shell pidof <pkg>` + `dumpsys meminfo <pid>` (`TOTAL PSS`, app; memoryinfo asks `dumpsys meminfo` by package name, which on the lab emulator after about 12 hours up answered the whole device's summary that Appium could not parse, while the pid form still answered the app's section; `pidof` exiting 1 or `No process found for` is the app not running), `mobile: batteryInfo` then `getPerformanceData batteryinfo` (device), `getPerformanceData networkinfo` (Android's Xt statistics: the whole device, running totals reported as deltas between samples), `mobile: shell top` first (the app's main process, looked up by name every sample; top counts 100 per core and its figure is divided by the core count), then `getPerformanceData cpuinfo` (Appium matches the app's line in `dumpsys cpuinfo`, a minutes-long average that lists only processes that used CPU, so it is the source only where top cannot run: other providers, or a server without the shell feature; its "Unable to parse cpu usage data for '<pkg>'" is no row for the app, read as not running or idle, and the app note says "app not running or idle"), `mobile: shell dumpsys gfxinfo <pkg> reset` (janky share and P90 frame time since the previous read, which reset them; the read at the probe or a re-probe, at session open and after a renewal, only resets them and publishes nothing, since it covers frames since the app started, so the first frame values cover the frames since the probe: `metricSource.resets`), `mobile: shell dumpsys thermalservice` (battery temperature). `mobile: shell` sources are sent only with providers `local` and `kobiton`; a local Appium must be started with `--allow-insecure=uiautomator2:adb_shell`; a refusal says so. The app is `appium:appPackage`, else `config.appium.app.id`, else `mobile: getCurrentPackage` at session open (`app_package_from`); only a well-formed Android package name goes into a command. iOS tries `mobile: batteryInfo` only (a simulator answers no level) and marks the rest unavailable; unverified without an iOS runtime. A provider implementing `deviceprovider.MetricsReader` is tried first for every metric (seam only; no provider has one), and `deviceprovider.MetricsArtifactProvider` / artifact kind `device_metrics` is the post-session seam. **Sampling never runs inside a step**: the session is guarded by one lock that a step (`Execute`), `BeginIteration` and `RenewSession` hold throughout; a sampling tick takes it only if free (`TryLock`). A tick that finds it held makes a round *owed* (`deviceSampler.owedTick`): the next step's start, after it takes the lock and before its `StartTime`, or the next `BeginIteration`, takes one round for that tick. Rounds follow the ticks, not each other: an owed tick less than half an interval after the tick the latest round served (or the session's probe, which settles anything owed before it) is covered by that round and takes none, and a round late for its tick does not push the next one later. No two rounds start less than half an interval apart: an owed round due sooner waits for a later step, and a tick on a free session within half an interval of a round's start (one taken late at a step's start) is owed to a later step like a held tick. Owed tick times are kept on the monotonic clock (`tickMark`), so a wall-clock step does not affect them. So an observer whose steps run back to back (the usual journey) gets a round per tick, on average one per interval, each up to half an interval plus a step's length after its tick: its journey slows by up to one round per interval, its measured times do not. At most one round is owed and at most one is taken per step. While no round could read anything (sampling halted, no session, no source kept or waiting for a re-probe; `deviceSampler.canSample`) a tick owes nothing. An owed round runs even if the step's context is cancelled meanwhile (the 5 s cap still bounds it), so a stopping run never abandons a command mid-round; a step whose context is already done takes none. A step ready while a round is in flight waits, and its `StartTime` and clock start after the round; the wait and an owed round the step took are its `step_wait_ms`, not in its time, and are also added to the result's `ExcludedTime`, so the transactions and iteration around the step leave them out too (load runs and debug replay alike; a retried step's attempts each exclude their own, and the published attempt's `step_wait_ms` is their sum). An owed round taken at `BeginIteration` is iteration setup, outside the iteration's time, and its samples ride on the next step's result. `skipped_ticks` counts only ticks that got no round: an owed tick is counted when another tick finds the session held before its round was taken, when the next tick finds the session free first, or when sampling is stalled; a tick still owed when the virtual user stops is not counted. A round may spend at most 500 ms of commands, judged after leaving out each source's declared window (`metricSource.window`: 250 ms for `top`, which measures over a fixed window) and the measured hub round trip per command (two for the pid memory source). The round trip (`hubRTT`) is measured at session open and each iteration whenever the sampler is on, whatever `hub_correction` says (steps still use it only with `hub_correction` on). An answer that found no app (`errNoAppProcess`) is not judged. After three over-budget rounds in a row, whichever sources were the slowest, the third round's slowest optional source (any but memory) is dropped for the session, and several slow ones are shed one at a time; when memory alone is over the budget nothing is dropped and memory's `note` says so (re-evaluated every round, whether or not memory was read). That exemption has no limit of its own: while memory alone is over, the optional sources keep running however long they take, the over-budget count restarts every round, and a round may run well past 500 ms, bounded only by the 5 s round cap. A round under budget resets the count. With `hub_correction` off the round trip is measured for the sampler at session open and then at most once a minute (`samplerRTTRefresh`), not at every iteration. When memory alone is over, nothing is dropped and memory's `metric_sources` entry carries a `note` until a round is under budget again. Probe and re-probe rounds are not judged (cold commands). A round is cut off after 5 s. The source that ran past it is blamed only if it used at least half the cap itself (an optional one is not asked again, memory after three such rounds); one cut off because earlier sources used the time is not, and its partial time is not judged either. The values read before the cut are kept. Because cancelling the request does not stop the server, sampling then stalls (ticks count as `skipped_ticks`) until a step's command has been answered (`webdriver.answered`; a step that sent nothing leaves the stall), and that step carries warning code `appium_device_sample_timed_out`: its time may include what was left of the abandoned command. The session-open probe shares one 5 s deadline. A source it asks that fails or hangs (at least half the deadline) is rejected for the session and never asked again (one transient failure at the probe is enough: accepted, since the probe runs once per session); `getCurrentPackage` is judged the same way, and when it hangs the app's metrics say "no app package: mobile: getCurrentPackage did not answer …" and it is not asked again; sources it left no time for (or app sources, when `getCurrentPackage` used the time) say "not probed: the probe ran out of time" and are re-probed after a round's kept sources, in the first round after a step; a re-probe that resolves the app updates `app_package`/`app_package_from`. A source failing three samples in a row is marked unavailable and not retried; a source given up on that way, or after hanging past the round cap, hands each metric that has a later source this session may still try (memoryinfo's pid fallback, `top`'s cpuinfo) to a re-probe, at the end of the same round or once a stall clears, and the later source takes over; when none does, the record still names the lost source; the app not running (memoryinfo's `dumpsys meminfo … exited with code 1`, gfxinfo's `No process found`, no `top` row) is not a failure, so app metrics return when the app does. After three samples in a row without the app's process the source's `app_note` says "the app's process was not found in 3 samples in a row (app not running, or check appium:appPackage, now …)"; a wrong or uninstalled package, a process not named after the package (`android:process`), or `getCurrentPackage` picking the launcher look the same. Two samples in a row that find the process clear it, so an outage changes the record at most twice; a re-probe that finds the app clears the notes. A sample with no values is not kept. Appium retries before reporting no process (`getPerformanceData` memoryinfo and cpuinfo: about 1.1 s each on the lab emulator, app stopped or, for cpuinfo, idle), so those sources (`slowAbsence`) sit out the next `absenceRest` (2) rounds after such an answer. cpuinfo's no row while another app source (memory, top, gfxinfo) found the process in the same round is recorded as `cpu_pct` 0 (idle); without that, the value is missing and counts toward `app_note` (so in the round after the app came back, while memory still rests, an idle app's CPU is missing rather than 0). "Three samples in a row" counts samples in which the source was asked: with the rests, about 7 rounds (~35 s at the default interval) for memoryinfo and cpuinfo. An app that never runs (wrong or uninstalled package) costs about 2.2 s of device time (memoryinfo plus cpuinfo) every third round; it is not judged against the budget, a step that waits for it leaves the wait out of its time, and `app_note` explains. cpuinfo's entry always carries a fixed `note` ("dumpsys cpuinfo window average, not per interval; …", including that a format this Android build reports differently looks like idle). A sampler halted by a panic neither samples nor re-probes. Any of these changes re-attaches the device record. A panic in a source or parser stops sampling for that virtual user and marks every metric unavailable with the reason; the session goes on. Retried attempts pass their samples, their `device_observer` record (when the published attempt has none) and the `appium_device_sample_timed_out` warning on to the attempt that is published (`protocol.CarryDeviceSamples`), before any early return; samples that then exceed 120 are counted in that result's own `trimmed_samples`, apart from the running `dropped_samples`. Samples taken after a virtual user's last step, and a session record that changed after it, are flushed before Teardown (`protocol.DeviceSampleFlusher`; the engine's `flushDeviceSamples` records them as a `device_samples` result that only the metrics collector reads). Each round is one `protocol.DeviceSample` (values, per-metric sources, generator timestamp, round time, and `interval_ms`: the time since the session's previous round, the probe included whether or not it kept a sample, which is the span its counter deltas and frame values cover, since a counter or resetting frame source that did not answer in the previous round (cut off at the cap, failed, resting, or new) publishes nothing in this one and only starts a new span (`deviceSampler.readIn`); the probe's own sample, at session open or after a renewal, has none); a counter's baseline is kept per metric and source, so when a source given up on hands a counter to a later source, the later source's first total only sets its baseline; pending samples (at most 120) ride on the next step's result as `ClientMetrics.Device` with the session's sample count and skipped ticks. `ClientMetrics.HasBrowserMetrics` keeps these results out of the browser summaries and the archive's browser diagnostics; result sinks, debug replay and the archive transaction rows keep the samples. The metrics collector keeps a compact copy (`protocol.CompactDeviceMetrics`) and sums each window into a `protocol.DeviceSummary` per device label (`pkg/protocol/device_summary.go`): each metric's count, average, maximum and latest value (by sample time) with its source; each device's sample, skipped-tick and dropped-round counts as window counts, never running totals; at most 64 labels (later ones count under `__other__`) and 32 metrics per device; and the flushed session records, at most 32 per window (the rest counted in `sessions_dropped`). Each window's samples are published once (`LatestSnapshotTakingDevice`): locally on the live point; in a distributed run each generator sends its window as `MetricsBatch.device_summary_json` (proto fields 50/51, version 1, at most 256 KiB, session records shed first), and the controller holds each generator's windows until the next point it installs, which takes them once, merged by label (counts add, averages weighted by sample count, the latest value wins), so a generator that finished early repeats nothing. When another controller takes over the run (HA adoption after a leadership loss), windows accepted but not yet published are lost from the live metrics and history (held windows are not checkpointed; which windows were counted is), and a window the old controller already published can be counted again (the checkpoint is written at most every 2 s); the archived report, built from the generators' archived intervals, is unaffected. The live payload and the stored history carry the summary as `device` (column `device_json`, migration 123, SQLite and PostgreSQL), as do the archive's interval summaries (and their CSV/Parquet exports); the archived report merges them into `device_metrics` and lists the flushed session records in `device_sessions`. `device_sessions_stale` counts the flushed records left out before the report: past a window's 32 or shed for size on a generator, or past 32 when the controller merges the generators' windows of one interval (those VUsers' listed sessions may be older); it is also included in `device_sessions_omitted`. The dashboard does not chart them yet. Opt-in lab tests: `TestRealAppiumSamplerReturnsMemoryAndBattery`, `TestRealAppiumMeminfoByPid`, `TestRealAppiumSamplerKeepsUpWithBackToBackSteps`.
- **App launch timing (`appium_launch_app`)**: `pkg/protocol/appium/launch.go`. Fields: `params.mode` `cold`|`warm` (required), `target` + `params.using` (required: the element proving the app usable; locator default `accessibility id`), `params.bundle_id`, `params.activity` (Android only), `params.timeout_ms` (element bounds). `params.settle`, `params.ready` and `params.ready_using` are refused: a launch is always a `ready` settle on its target. **The app**: `params.bundle_id`, else `appium:appPackage`/`appPackage`/`appium:bundleId`/`bundleId` (on iOS only the last two) from the requested capabilities, then the answered ones, then `config.appium.app.id`, with `appium:`-prefixed keys also looked up unprefixed inside `appium:options`. Validation accepts a launch without `bundle_id` when `config.appium.app.id` is set or the capabilities name `appium:appPackage`, `appium:bundleId` or `appium:app` (an app file path or a cloud upload such as `bs://…`, also inside `appium:options`), and otherwise refuses it naming `params.bundle_id`. With `platformName` iOS, `appium:app` and `appium:appPackage` do not count: the launch needs `appium:bundleId`, `config.appium.app.id` or `params.bundle_id`, since an iOS session is not asked which app it opened with. On Android with `appium:app` alone the runtime uses the package the server answers, else the app the session opened with, looked for only in a script with a launch step (the engine sets `appium_launch_steps`): as a session opens (the device sampler's resolved package, else `mobile: getCurrentPackage`, before any step can close the app and leave the launcher in front), never taking a system app in front instead (`com.android.systemui`, the permission controllers, `com.miui.home`, any package containing `launcher` or `packageinstaller`); while none is found it is looked for again as each later session opens, and once found it is kept for that virtual user's sessions, renewals included, unless a launch of it finds it not installed or never shows its ready element (then it is dropped and looked for again). Validation refuses an `appium:app`-only launch without `params.bundle_id` when `appium:autoLaunch` is false; at run time, with nothing found, the step fails naming `params.bundle_id`. **Platform**: `platformName` (requested, then answered), else inferred: an Android package or activity capability means Android, a `bundleId` iOS. Validation refuses `params.activity` when the capabilities are iOS (`platformName` iOS, or a `bundleId` with no `appPackage` and no `platformName`), and so does the runtime. **Activity**: `params.activity` must match a class-name pattern (`.Main`, `com.example.Main`, `com.example/.Main`; no `$` or other shell characters, because it reaches the device's `am` command) and, in its `pkg/.Act` form, name the launched app's package (checked in the DSL and at runtime); a bad one fails the step. Without it, the session's `appium:appActivity` is used when the launched app is the session's (`appium:appPackage`, or the app an `appium:app` session opened with); a capability the pattern refuses (an inner class with `$`) or that names another package leaves the app to `mobile: activateApp`, with `activity_note` in the evidence. `mobile: startActivity` is used only on a UiAutomator2 session (`automationName`, case-insensitive); on any other driver the app is activated, with a note. **Preparation** (untimed, `ExcludedTime`): `mobile: queryAppState`; state 0 fails the step (not installed). Cold: `mobile: terminateApp` unless the state is already 1, then `queryAppState` every 100 ms until 1 or 2 s pass. State 1 proceeds; state 2 or 3 means the OS started the app again in the background (an app it keeps alive, such as `com.google.android.deskclock`): the launch goes ahead (`restarted: true`) and the OS's WARM answer counts it warm with the mismatch warning; state 4 (still in front) fails the step with error `appium_launch_precondition_unmet: … (app state 4) …` (class `other`), and state 0 with `appium_launch_precondition_unmet: <app> is not installed on the device …`. Warm: `mobile: backgroundApp {seconds: -1}` when the state is 4, then poll until it is not 4; still 4 after 2 s fails the same way; an app that is not running is launched (and counts cold with the mismatch warning). On iOS an unknown state (0, or no answer) counts as in front here: the app is sent to the background and polled until the state is known and not 4; still unknown after 2 s, it is launched with warning `appium_launch_state_unknown`, evidence `not_counted`, and no `launch_ms`, `launch_cold_ms` or `launch_warm_ms`. On XCUITest, a command that opened an app or brought it to the front (`appium_launch_app`, `appium_activate_app`, an `appium_execute` such as `mobile: deepLink` or `mobile: backgroundApp` with a number of `seconds` of 0 or more, and the relaunch after a crash) holds the session until 1 s after its answer (`ExcludedTime`), also when its answer was lost or the wait for its screen failed, because taps sent while the app zooms open can miss; a warm `launch_ms` ends at the ready element, before that animation does. A precondition failure launches and measures nothing, records `precondition_unmet` in the evidence, keeps the requested mode as its `device_launch` tag, and a retry repeats the same mode. **Start**: with an activity, `mobile: startActivity {intent: "<pkg>/<activity>", wait: true}` (`am start -W`; does not need the `adb_shell` insecure feature), else `mobile: activateApp`. A nonexistent activity makes Appium answer HTTP 500 (`am start` exited 1, `Error type 3`) and the step fails at once; an `Error:` line in the answer also fails it at once rather than waiting out the ready element. A `Status:` other than `ok` (`am start -W` giving up its own wait, `Status: timeout`) is no OS launch time, not a failure: it is kept as `os_status` in the evidence and the ready element decides; a launch that then finds it succeeds with warning `appium_launch_os_status` and counts no `launch_cold_ms`/`launch_warm_ms` (its first look comes only after am's whole wait, so its `Duration` is am's wait, not the app's launch); the row still carries its `device_launch` tag and that `Duration` into transaction rows, percentiles and SLAs, so exclude rows carrying `appium_launch_os_status` from launch figures. The ready element's wait (`timeout_ms`) runs from the start command; a start command that answers after it has run out still gets one look before the step fails. **`launch_ms`** is the time until the ready element is usable: MP3.1's ready settle, from sending the start command to the return of the first `findElement` that finds the target, less `hub_rtt_ms` (with `hub_correction` on). It is the step's `Duration` (transaction rows, SLAs and baselines get it through the engine's settled-step path) and equals `device_step.ui_ms`. It is later than Android's `TotalTime` (the first frame): `am start -W` answers only after that frame, and the hub correction removes one round trip while the start command and the look for the ready element each take one, so `launch_ms` is never below `TotalTime`. **OS figures**: `am start -W`'s `LaunchState` (COLD, WARM, HOT), `TotalTime` (`os_launch_ms`, kept whenever above 0, whatever the state) and `WaitTime` (`os_wait_ms`). `Warning: Activity not started` (task brought to the front, or the intent delivered to the activity on top) is OS state `hot`; such answers usually carry no `TotalTime` (or 0), so `os_launch_ms` is then absent. `activateApp` and iOS report no OS state: `os_launch_ms` is absent, never 0. **Mode rule**: counted as `cold` when the OS reports COLD and `warm` when it reports WARM or HOT; with no OS state, by the app state just before the start (1: cold; 2, 3, 4: warm); otherwise as requested. When that differs from `params.mode` the step succeeds with warning `appium_launch_mode_mismatch` and is counted under the OS mode (`counted_as`, `counted_from`: `os`, `app_state` or `requested`). Evidence `protocol_evidence.device_launch`: `mode`, `counted_as`, `counted_from`, `app`, `activity`, `activity_note`, `start_command`, `app_state_before`, `terminated`, `backgrounded`, `restarted`, `precondition_unmet`, `os_state`, `os_status`, `os_launch_ms`, `os_wait_ms`, `launch_ms`, `not_counted`. A ready element that never shows fails as `timeout` (`NotRetryable`), its error ending with the launch state the OS reported, its evidence kept. A launch that failed after its start command is timed as a measured one: from that command to when the step stopped (the ready settle giving up, taken before the idle wait is restored), less `hub_rtt_ms` with `hub_correction` on (a round trip longer than that time leaves 0 with `appium_hub_rtt_exceeds_ui`, as on a measured launch); the preparation and the restore are `ExcludedTime`; one that failed in preparation launched nothing and keeps the whole step as its `Duration`, as other failed device steps do. **Engine**: the result sets `DeviceLaunch` (cold|warm, also on a failed launch, and the requested mode on one that failed before it launched, such as on a lost session) and never `DeviceTransition`, so MP3.2's built-in 2 s target never judges launches; the engine tags the step row, and a transaction holding one launch and no other settled step, with property `device_launch` (`protocol.DeviceLaunchDimension`) `cold` or `warm`; a transaction holding a launch and any other settled step, or launches of both modes, gets `device_launch: multiple` and, if it holds a transition, `device_transition: multiple` (`Result.DeviceLaunches`); the iteration row never carries it. A retried launch is counted once on the open transactions, under the mode of its latest attempt (the published row's), replacing an earlier attempt's. Because a launch the OS reports as the other mode is counted under that mode, a launch step's own transaction rows and any SLA on its name mix cold and warm samples: filter by `device_launch`, or read `launch_cold_ms` / `launch_warm_ms`. `device_launch` is reserved in `property_analytics`, admitted as a joint-evidence engine category, and does not count toward the four promoted archive dimensions. **Metrics**: a successful launch adds a `protocol.DeviceMetrics.Measures` entry (`launch_cold_ms` or `launch_warm_ms`, source `appium_launch_app`, stamped with the moment the ready element was found; `protocol.DeviceMeasureNames`, never sampled) to the step's `ClientMetrics.Device` (created with the sampler's running counts, or none without a sampler); the metrics collector adds measures to the window's `DeviceSummary` per device label (`DeviceSummary.AddMeasures`: count, avg, max, last; not counted as sample rounds), so they ride MP2.2's live, history, archive and report plumbing; percentiles come from the step's transaction rows. Retried attempts carry measures on (`CarryDeviceSamples`, at most 16). The editor's insert dialog starts an `appium_launch_app` step with `params.mode: cold` (`ACTION_TYPE_TEMPLATES` in `scriptActionTemplates.ts`). A script with an `appium_launch_app` step requires generator features `device_launch_v1` and `device_timing_v1`. Limits: an app the OS keeps alive cannot be cold-launched reliably (it comes out warm with the mismatch warning); `com.android.settings` reports state 1 while in front and refuses `terminateApp`, so it is unsuitable; the first cold launch after an install includes first-run work (discard it or run a warm-up iteration). Measured on the lab's Android 16 emulator (not a real device) with cold launches of Contacts (ready element `com.google.android.contacts:id/open_search_bar`), 12/21: `launch_ms` 604-848 ms against `TotalTime` 327-463 ms, a median gap of 395 ms in one run and 450 ms in another, so the 150 ms accuracy target (`launch_ms` within 150 ms of the OS's figure) is not met. About 35 ms is the start command's adb overhead; the rest is the first `findElement` after the launch, which waits for the app's UI thread (a find takes ~7 ms on an idle screen and ~380 ms right after the launch, returning at the same moment whether sent at once or 300 ms later). In an earlier run camera2, whose UI thread is free after its first frame, gave gaps of 89-200 ms. Warm (hot) Contacts launches on the same emulator: `launch_ms` 186-363 ms. Opt-in lab test: `TestRealAppiumColdLaunch` (Contacts; one warm-up, five cold and five warm launches; asserts `launch_ms` is never below `TotalTime` and the median gap is under 1 s).
- **Crashes and not-responding events**: `pkg/protocol/appium/crash.go`; always on for Appium sessions (generator feature `device_crash_v1`, required by every Appium script). **Log reading (Android)**: at session open (and after a renewal) the observer lists the log types (`GET /session/:id/se/log/types`, falling back to `/log/types`) and reads `logcat` once to discard the backlog, so crashes from before the session are not the run's; afterwards each `POST /session/:id/se/log` returns only new entries. iOS logs are not read: the syslog crash format is unverified, so reading it after every step would cost a command for nothing (see **iOS app state** below). **When**: after every step, under the session lock in the gap after it (before the next step or a sample round can run), and at each iteration's start; the read happens after the step's `Duration` is fixed and its time is added to `ExcludedTime`, like the sample wait, so neither the step nor the transactions around it carry it (about 2-5 ms on the lab emulator). It runs in the step's post-processing rather than the sampler tick because the sampler is off for `generic` and skips ticks during busy runs, and attribution needs a read right after each step. **Detection (Android)**: an `AndroidRuntime` `FATAL EXCEPTION` block whose `Process:` line names the app (the package or one of its `package:name` processes) is a crash: exception type and message, top 12 `at` frames, log time. A native crash is named by the tombstone's `DEBUG` lines, `Cmdline: <process>` or `pid: N, tid: M, name: …  >>> <process> <<<`, which carry the full process name (libc's `Fatal signal … pid N (<comm>)` cuts it to 15 characters, so it only lends the signal); verified on a synthetic tombstone excerpt, not yet on a device. `ActivityManager: ANR in <process>` (authoritative, written after the stack dump, ~13 s after the input timeout on the lab) and `WindowManager: ANR in Window{… <package>/…}` are a not-responding event; lines of one event within 30 s count once, also across reads, and an `ANR in <other app>` line ends the block. A block a read ends inside of is carried to the next read; when the step's read ends inside a crash block the log is read again (at most twice, 50 ms apart) so the event leaves with its exception and frames. A tombstone's signal is paired on its `pid:` line only; signals older than 30 s are dropped, and so is one whose tombstone turned out to be another process's. Another app's lines, and any line not in threadtime format, detect nothing. **Watched apps**: a set of at most 4, most recent first: `appium:appPackage`/`appium:bundleId` (never dropped), and every app the script brought forward, an `appium_activate_app` whose command returned OK or an `appium_launch_app` whose start command succeeded, even when the step then failed, switched before that step's own log read (so an app that crashes on its first launch is caught). Without either, the app an `appium:app` session opened with, the sampler's app, or the Android app in front when the session opened is watched until the script brings one forward. At a renewal the fallback is derived again: the app an `appium:app` session opened with (or the sampler's) goes first; an app merely found in front ranks after the script's most recent app; the script's other apps (kept across renewals) follow. A crash or not-responding event of any watched app counts, named with its package in the message and the evidence (`app`); only one of the app expected in front fails a step (below). "In front" means the last app the script activated or launched (else the capability or fallback app), with one exception: when a step fails and a watched app crashed or stopped responding during it, that app may have been on screen after all (the script came back to it with a back tap, say). Such an event becomes the step's outcome, and that app the one in front again and the relaunch target, only when all of these hold: no event of the app in front was found (one that was is the outcome and the relaunch target, whatever else was found); the step did not itself bring an app forward and could not have (any `appium_launch_app`, `appium_activate_app` or `appium_execute` step, the last because it can run `mobile: startActivity` or `mobile: activateApp`); and `mobile: queryAppState` on the app thought in front does not answer 4 (foreground; an error counts as foreground). Then one event is promoted, the latest (then the smallest package name), and the message (`taken as the app on screen`) and the excerpt (`taken_as_in_front`, `instead_of`) say so; otherwise every such event stays a background warning and the step keeps its own error. Each event is judged as of when it was found: one found between iterations keeps that judgement at the next step, whatever that step activates or launches. The launcher and system packages (MP2.3's deny-list) are never watched. The `device_observer` record says which app is most recent and why (`crash_watch_app`, `crash_watch_from`: `capability`, `app_id` (`config.appium.app.id`), `script_step`, `opened_app`, `sampler`, `app_in_front`), lists the set when it holds more than one (`crash_watch_apps`), or says why none is watched, or why an iOS app's crashes would not be noticed (`crash_watch_reason`). **App-state fallback (Android)**: only when the session's log is unavailable (a server that blocks the log command, or three failed reads in a row; `crash_log_unavailable` says why, `crash_log_source` names the log read otherwise; an unavailable log is probed again every 5 minutes or 50 steps, before a step's command (so the backlog it discards ends before that step's own lines, and its time is `ExcludedTime`; if that step fails, the app-state check below still runs, since a crash while the log was unreadable went with the discarded backlog, noted as such), and `crash_log_recovered` records when it became readable again): after a failed `appium_tap`, `appium_type` or `appium_wait`, or an `appium_launch_app` whose start command succeeded, `mobile: queryAppState` answering 1 (not running) twice, 300 ms apart, is a crash (`source: app_state`), unless the script closed the app itself or a crash was already counted and the app has not been back since (a successful relaunch, launch or activation of it, or a successful step that needed it). A launch that failed in preparation or in its start command never counts. With a readable log that shows nothing, a failed step keeps its own error. **Step outcome**: the step during or after which an event was found fails with `app_crash: <app> crashed: <exception>: <message>` or `app_not_responding: <app> stopped responding: <reason>` (any error of its own appended), `NotRetryable`, when the event is the app's expected in front (or the app-state check's). An event of a watched app behind it (the capability app after the script activated another) is counted (crash counts, root-cause series, session record) and attached to the step as `protocol_evidence.device_background_crash` (the excerpt plus `relaunch: "skipped: not in front"`) with warning `appium_background_app_crash`; the step, which did not use that app, does not fail, and the app is not relaunched (the script's own activate or launch brings it back). A retried step's published attempt keeps an earlier attempt's background crash and its warning (`protocol.CarryDeviceSamples`): moved over and marked `from_earlier_attempt: true` when the published attempt has none, else kept as its `earlier_attempt`; only the most recent earlier excerpt is kept, never a chain. The 8 KiB bound applies to the excerpt with `relaunch` in it. An event found at an iteration's start fails the next step, marked `(detected before the step began)`. Such a step carries no launch measure; if its own command succeeded, or the event came from before it, it is also no transition (MP3.2) or launch row (MP2.3). On a retried step the published (latest) attempt decides what the open transactions count, so a first attempt's transition is taken back when the last attempt is such an untagged crash. Error classes `app_crash` and `app_not_responding` are matched by prefix before status codes. Evidence `protocol_evidence.device_crash` (at most 8 KiB): `kind`, `source`, `app`, `process`, `exception`, `message`, `reason`, `frames`, `lines`, `timestamp`, `detected_before_step`, `events`. A crash that coincides with a lost session is not counted (the session's log cannot be read any more). **Relaunch**: the next step (unless it launches, activates or closes an app) first runs `mobile: activateApp` on the app that crashed, only if it is still the app expected in front, outside its clock and in `ExcludedTime`, never a launch measurement; after a crash (the crash is logged before the process dies) it first waits, at most 2 s, for `queryAppState` to say the app is gone, since activating the dying process brings it forward just before it dies. Evidence `protocol_evidence.device_relaunch` (`app`, `wait_ms`, `app_state_before` when the app never went, `relaunch_ms`, `error`); `config.appium.evidence.relaunch_after_crash: false` turns it off. **Counts**: `ClientMetrics.Device` carries `crash_watch` (only while the session watches an app, the one thing either detection needs: a readable log's lines count only for a watched app's process, and without a log, as always on iOS, the app-state check asks about the app (an iOS session claims the watch only once that check has shown a watched app in front, or a stop was counted, so a wrong bundle id, an app only seen behind another one or a server that gives no state never makes a measured zero; it keeps the claim when the app leaves the front); a session watching no app claims no `crash_watch`, so its device's zero is not taken as a measured zero) and the session's running totals `app_crashes` / `app_not_responding` (on a session's first step, whenever a total changes, and on every result with device metrics); the engine turns them into window counts per device label in `DeviceSummary` (`app_crashes`, `app_not_responding`, `crash_watch`, `no_hang_watch`), which merge across generators; a session with no device label and nothing counted lists no device. The run report's merged summary is the run total; `protocol.DeviceCrashRunningTotals` derives the per-interval running totals (MP7.2's crash SLA) and `protocol.DeviceCrashWindowCounts` the per-interval counts (all of them count the crashes of every watched app, companion and fallback apps included, background crashes too) root-cause analysis reads as `device/<label>/app_crashes` event series. A crash after the last step is counted at the end-of-session flush. **iOS app state**: `pkg/protocol/appium/app_state.go`. An iOS session asks `mobile: queryAppState` for the app expected in front: at session open, after every step (outside the step's `Duration`), before a `stable` step settles, about every 2 s while a step waits for an element, a text or a screen (in the pause between two looks, not in the first second after the step's command, and less often when the answer is slow), at each iteration's start and at the end-of-session flush. 4 is in front, which a frozen app answers too. 1 twice, at least 300 ms apart, from an app last seen in front that the script did not close is a stop: it ends the step's wait at once and is an `app_crash` event with `source: app_state` and `last_in_front`; the message says "stopped", as iOS gives no reason. 1 from an app last seen behind, 2 and 3 are no crash and are named on the step in `device_step.app_state` ("the app ended in the background", "the app left the front"; "the app was not running" for one not seen running since the session opened or since its last stop, which an app that is not installed answers too). 0 is unknown, not "not installed", and no answer within 5 s shows nothing. Neither fails a step: a check that gets no answer leaves the wait it is in the time to look again, and a launch goes on with the state unknown (a warm one is then not counted). The script closes an app with `appium_terminate_app`, a launch's preparation, or an `appium_execute` of `mobile: terminateApp`, `killApp`, `removeApp`, `clearApp`, `installApp`, `setPermission` or `resetPermission`, or of `mobile: simctl` with `terminate`, `uninstall`, `install` or `privacy`; the space after `mobile:` does not matter. **WebDriverAgent gone**: a lookup hides it (the driver answers every failed lookup as "no such element"), so the state check shows it: two `Could not proxy command to the remote server` answers at least 1 s apart are `session_lost` ("WebDriverAgent stopped answering"), one is not. **No freeze detection on iOS**: `ClientMetrics.Device` and `DeviceSummary` carry `no_hang_watch: true` beside `crash_watch`, and `app_not_responding` is then not measured: the report's device row has `not_responding_unavailable` ("not measured on iOS") in place of `not_responding`, root-cause analysis gets no `app_not_responding` series, the dashboard's history points have no value for it, a baseline row says so, and a device SLA on it is never a pass (the user guide's section Device SLAs, baselines and gates). A label counts as such once any of its sessions said so; an event counted under it still counts. Results without the mark (Android, and generators older than it) keep the meaning of `crash_watch` for both counts. Seen on the iPad simulator only. **Full device log**: kept with `config.appium.evidence.device_log` (see Device log (MP4.3) below). **Provider crash logs**: `deviceprovider.CrashLogProvider` is the seam for a cloud's post-session crash log (BrowserStack); no provider implements it yet.
- **Video and screenshots (MP4.1)**: `pkg/protocol/appium/evidence.go`. `config.appium.evidence.video: true` records the screen through Appium itself; a generator needs feature `device_video_v1` only when video is on, `video_segment_seconds` is not its default, or `keep_pixels_after_sensitive_input` is true. Commands: `POST /session/:id/appium/start_recording_screen` (`timeLimit` 180, `forceRestart`, `bitRate` 1 Mbit/s on Android; no `videoSize`) and `stop_recording_screen`, whose base64 MP4 is decoded as it streams into a scratch file. Nothing is recorded unless the engine bound a handoff to a run archive (`protocol.DeviceEvidenceBinder`), so replays and shakeouts record nothing. **Segments** are cut after `video_segment_seconds` (default 120, 10 to 170, below Android's 180 s recorder limit) before the next step or, while no step runs, by the evidence loop (it takes the session lock only when it is free, so a cut never overlaps a step; a step that waits for one leaves the wait out as `ExcludedTime`). Each finished segment and screenshot is handed to the archive as it is ready and its scratch file deleted once the archive has it. A step's own artifacts go to an outbox as the step ends (while it still holds the session) and the evidence loop, woken by the step, hands them off without taking the session, so back-to-back steps never hold them up and the hand-off is never part of the step's or a transaction's time; each tick drains the outbox too. An artifact the archive refuses is counted under the archive's reason, which marks the archive's device evidence incomplete; `no_archive` (the run has no archive to keep device evidence) is only logged, as there is no archive to count it in. A refusal for that artifact alone (`too_large`, `duplicate`, `invalid`, and `archive_quota`, the archive's room for optional evidence refusing this artifact's size) gives its bytes back to the virtual user's share, so later artifacts are still tried. But once `archive_quota` refuses one of its video segments, that virtual user records no more video (`protocol.DeviceEvidenceShare.StopVideo`): the segment in progress is stopped without pulling it and counted `archive_quota`, no new one starts, in a renewed session or a parallel branch either, and no further cloud provider video is fetched (the teardown hands each session's cloud video off as soon as it is fetched, so a refused one stops the fetch of the rest, which are counted `archive_quota`); its screenshots are still taken and kept while they fit. An `archive_quota` refusal of a screenshot stops nothing. A run-wide refusal (`run_byte_limit`, `artifact_limit`, `no_archive`) and `session_limit` (the archive lists no more sessions, so neither the refused session nor a renewal of it could be listed) use the share up for good (no later refund gives any back), so that virtual user records nothing more, video or screenshots. While runtime credentials cannot be redacted, nothing is handed off: each artifact is counted `handoff_failed` with no text (an omission the device had already counted keeps its own reason), which marks the device evidence incomplete too. The recording start is the midpoint of the start command, and each segment says how far off its offsets can be (`index_error_ms`, half that round trip). A start the server refuses is counted `recording_failed` once and tried again a segment later; after three refusals in a row the session stops trying and its record says `video_unavailable` (a start refused because the session is already gone is not counted). **Stopping.** A virtual user that leaves normally (its iterations done, the duration's end, a ramp-down, a scale-down, a graceful stop) keeps everything: a segment cut at the start of a step it was shed in is still pulled (within the teardown's time, and no new recording starts after it), its last segment is pulled within the teardown's time (`APEXLOAD_TEARDOWN_TIMEOUT`; at most 10 s for a parallel branch), and every session is deleted, lost ones from earlier renewals included. Only an explicit hard stop or abort of the run (`protocol.RunHardStopObserver`, the engine's run-level stop context, which the duration end and shedding never cancel) cuts things short: a pull under way, at a step's start or at the finish, stops at once and that segment is counted `run_stopped`, and lost sessions from earlier renewals are not deleted again (the hub's own timeout frees them); the current session is still deleted. Teardown works in this order: the last segment is stopped and pulled (that needs the session), the session is deleted, and only then is anything handed off and a cloud provider's video fetched, so a slow archive never holds the device. The deletes share one deadline: what is left of the caller's, but at least 10 s and at most 60 s; running out of it is not a hard stop. If the engine cannot start a protocol's teardown at all (no teardown slot freed in time), the artifacts still waiting, a failed step's screenshot included, are abandoned: their files are removed, their scratch released, and each is counted `run_stopped`. A retried step keeps one index entry (its final attempt's offset; the engine reports attempts through `protocol.StepAttemptObserver`) and only the final attempt's failure screenshot. **Screenshots**: every `appium_screenshot` step's image becomes a PNG artifact (`protocol_evidence.device_screenshot` names it); with video on, a failed step also keeps one. **Limits** (D-K3): 64 MiB per segment, 256 MiB of video per session, 1 GiB per virtual user across its sessions and parallel branches and 1 GiB per run, 2 MiB per screenshot, 200 screenshots per session, 4096 artifacts per run, and a generator-wide 1 GiB of scratch waiting for the archive. A segment is pulled only within what is left of all of these; with less than 1 MiB left it is stopped without pulling and counted once under the limit that ran out (`session_byte_limit`, `run_byte_limit`, `too_large`). The scratch room a pull reserves is an estimate (bit rate × segment length × 1.5, at most 64 MiB) that grows in 4 MiB steps as the video arrives; a pull the generator's scratch cannot hold is counted `run_byte_limit` without using up the virtual user's share. **Pixel rule** (D-K8): the virtual user's devices (the parent's and each parallel branch's) share one `protocol.DeviceEvidenceShare`. From the first step whose typed value, target, params or capabilities hold a secret-store value, raw or in any spelling the redactor knows (URL-escaped, base64 and the rest of `runtimeSecretRedactionVariants`), the running segment of that device is stopped and kept up to that step; every other device of the virtual user drops its running segment (`secret_withheld`), and no screenshot or video is kept afterwards. A secret used only in the hub URL never counts, nor one in a credential-named capability at the top level of the capabilities or at the top level of a known vendor options map (`bstack:options`, `sauce:options`, `lt:options`, `kobiton:options`, `tb:options`, `perfecto:options`); a credential-named key deeper down does count, and so do the device unlock capabilities (`appium:unlockKey` and the other `unlock*` names, and `kobiton:passcodeKey`), whose PIN, password or pattern Appium enters on the lock screen. Before a device's segment is stopped at teardown, the rule is checked again, so a segment that holds frames from after another device's secret is dropped. The session record says `pixels_withheld: secret_sent_to_device` (or `secret_in_capabilities`). `config.appium.evidence.keep_pixels_after_sensitive_input: true`, which only the script author can set (no import default, no runtime override), keeps them; the session record then has `pixels_opt_in: true` and, once a secret reaches the device, `pixels_kept_despite` (why the pixels would have been withheld). Only then is the opt-in used: the run archive's `device_pixels_opt_in_used` (`pixels_opt_in_used` on the sessions route) is set from `pixels_kept_despite`, not from the setting, and an artifact whose session record could not be published (runtime credentials not redactable) still carries that reason code to the archive. **Archive**: artifacts are `device_video_<recording>_<n>.mp4` and `device_screenshot_<recording>_<n>.png`, listed in `device_artifacts` with integrity descriptors among the archive's artifacts (the archive's artifact limit is 256 plus the HAR and device limits). The sessions (group, virtual user, session record, artifacts with their step index, omissions) are in the sidecar `device_sessions.jsonl`; the manifest keeps its name, descriptor and `device_evidence_session_count`, and a run keeps at most 200,000 index entries (`index_limit` past them). An archive lists at most 1,024 sessions; a file of a session past them is not kept unlisted but counted `session_limit` (on a generator, a local run, and when the controller merges the generators' sessions). When merging, the generators' sessions take the 1,024 slots in generator order, whatever order their sidecars are read in, so every collection attempt lists the same sessions (a replaced generator claims after every other one, and one that is dropped gives its slots back), and the files of a session that got none are not fetched at all; like every file the archive does not keep, they get no receipt and stay on their generator. A distributed run fetches each generator's sidecar first, on its own allowance (at most 64 MiB per generator, 128 MiB staged at once), then the files like native HARs (receipt kinds `device_video`, `device_screenshot`); the merged sidecar's room is reserved before any file is copied, so pixels near the limit never crowd the sessions out. Each generator's sidecar gets a receipt too (`device_sessions`), addressed to that generator even when none of its files were kept (all withheld after a secret, say), so the generator deletes it with the pixels. The files are not kept in the collection cache, so a collection retried after the generator is gone counts them `source_unavailable`. Safe exports carry neither the files nor the sidecar (`safe_export`). Routes: `GET /api/v1/tests/{id}/archive/device/sessions` (viewer; `can_download` is false once expired) and `GET /api/v1/tests/{id}/archive/device/artifacts/{artifact}` (editor, range requests; responses `video/mp4` or `image/png`; SHA-256 checked once per file, remembered with the file's identity; `410 retention_expired` after `archive_retention.device_evidence_retention_days`, default 7, counted from the archive's completion, else the run's end, else the archive's creation, and refused when none is known). **Object-store archives** keep device files lazy: materializing the archive for a report, its cache check, finalization, orphan recovery and CI evidence never download them (each is checked as the manifest's device entry), and the artifact route downloads the one file it serves into the reader cache, checks its SHA-256 once and serves ranges from it. An adjunct refresh fetches them before copying the archive. A cache validated on an earlier hit is not hashed again while its manifest is the same file (each file's size is still checked). A filesystem archive's device files are local and are hashed like any other file everywhere. Integrity verification never downloads an object-store archive's device files: a device file not yet downloaded is `not_checked` and counts as unverifiable, so the verdict is `verified_partial` with the reason "device evidence not checked until downloaded"; a downloaded one is hashed like any other file. CI run evidence says the same through `device_evidence_not_checked`, which counts the device files not downloaded yet: one already downloaded is hashed, once per copy (a copy its download or the artifact route already verified is not hashed again; the controller remembers up to 4,096 verified copies, as many device files as one run can hold, and forgets the least recently used first). A downloaded copy that no longer matches its descriptor is a damaged reader cache, not a damaged archive: it is removed, so the next request downloads it again from the object store, and counted as not checked rather than failing the CI check. The artifact route removes such a copy too (answering `409`), and a copy of the wrong size is downloaded again before it is served, as is a copy removed between its download and the route opening it. `apexctl` accepts a `verified_partial` verdict whose only unchecked files are such device files. In a distributed run, a generator whose sessions sidecar could not be fetched has its device files counted `sessions_unavailable` and not fetched. A starting generator, controller (`cmd/controller`) or desktop app removes device evidence scratch directories (`apexload-device-evidence-*` in the temp directory) untouched for an hour, so a process that died mid-session (a local run's included) leaves none behind; a live session refreshes its own every 10 minutes. **Cloud video**: `deviceprovider.ArtifactSource` is the seam for a provider that records the session itself: each session's video, the ones a renewal replaced included, is fetched once the virtual user's last session was deleted, as **Device clouds** above says. A parallel branch's device finishes its evidence under its own deadline (at most 10 s, cut at once only by the run's explicit hard stop) and then tears down under a fresh one, so evidence work never leaves a branch session open; a branch's provider video will mostly be `not_ready`, because the provider is asked right after the branch ends. The `browserstack` and `kobiton` adapters implement it. Lab (Android 16 emulator, Appium 3.9.1): `TestRealAppiumRecordsVideo` (4 s segments) kept three segments of 976,596, 1,043,890 and 664,280 bytes, each starting with an `ftyp` box (`mp42`), with increasing step offsets; `TestRealAppiumRecordsVideoAcrossIdleGap` (10 s segments, a 40 s idle gap between two steps) cut three segments during the gap, at 9.9 s, 20.9 s and 31.9 s, each handed off as it was cut, with start error bounds of 178 to 207 ms; `TestRealAppiumDurationRunKeepsTheFinalSegment` (pkg/engine: a 60 s duration-bound run through the group engine, 20 s segments) kept three segments, the last pulled after the duration end shed the virtual user, with nothing omitted. The emulator records at about 2 Mbit/s although 1 Mbit/s is asked for, which is why a pull's scratch reservation grows as the video arrives.
- **Device log (MP4.3)**: `pkg/protocol/appium/devlog.go`. `config.appium.evidence.device_log: true` (off by default; generator feature `device_log_v1`, required only when on) keeps every line each log read returns, from every process, in a `protocol.DeviceLogBuffer` per device session (16 MiB; past it the head and tail are kept and a marker line counts what was left out). The reads are the crash watch's (after each step, at an iteration's start, and the final drain in `FlushDeviceSamples` right before the engine takes the logs), so no command is added to a step. The probe's backlog is kept only from 2 s before the session was requested, and only with a known clock; without one it is dropped, as crash detection drops it. A stretch the log could not be read is marked by a gap line when it is readable again (also when the log is taken while still unreadable, and after a single failed read, since Appium's log read is destructive and a read the client gave up on may have dropped lines; the gap runs from the last good read; a read never sent because the step's context was already done marks nothing). A session lost under the log is drained once more (time in `ExcludedTime`) and marked by a line; a read that returns as many entries as the server's log buffer holds (10,000) is marked as possibly missing lines before it. A backlog read after a reprobe is never treated as the pre-session backlog, and the backlog window allows the clock's error bound. **Clock**: measured after the session's app is resolved, before the crash watch's probe. On Android with a provider that may use `mobile: shell` (`local`, `kobiton`) (the sampler has not found it refused), `date +%s.%N%z` is read first (`clock_source: shell_date`: nanoseconds and the device's UTC offset; error half the round trip plus 1 ms); a refusal turns it off for the session, and an answer that does not parse (a `date` without `%N` prints a literal `N`) falls back. Then `mobile: getDeviceTime` (format `YYYY-MM-DDTHH:mm:ss.SSSZ`; UiAutomator2 answers whole seconds; `device_time`), else `GET /session/:id/appium/device/system_time` (`system_time`), is read once; the offset is the device time minus the command's midpoint (a time to the second is taken at the middle of its second), its error bound half the round trip plus half the resolution, and the device's UTC offset places a line's local time (its year is the one nearest the measurement). If none answers, the log records `clock_unavailable` and is not linked. **Logs**: a renewal closes the session's log and opens the next session's (a new recording); the engine hands closed logs to the archive right after the renewal (`protocol.ClosedDeviceLogArtifactProvider`), at most 8 wait in the protocol (an older one past that is counted as not kept, `handoff_failed`). A log read but empty is not kept; a log never read is counted as not kept (`log_unreadable`), as is every log when the engine cannot scrub (`handoff_failed`). The engine scrubs every line (`engine.ScrubbedDeviceLog`) and keeps nothing while runtime credentials cannot be redacted. **Archive**: a device artifact `device_log_<recording>_<seq>.txt` (`text/plain; charset=utf-8`, 16 MiB bound), listed with its session in `device_sessions.jsonl` with a `log` description (platform, log type, apps, lines, what was left out, the clock); it shares the device evidence limits, receipts (kind `device_log`), lazy object-store fetch, integrity, safe-export exclusion and retention with video and screenshots. **Route**: `GET /api/v1/tests/{id}/archive/device/sessions/{session}/log` (editor; `410` after retention) reads a page through a sparse line index (an offset every 512 lines, the latest generator time per block, crash lines (AndroidRuntime `FATAL EXCEPTION`, libc `Fatal signal`, ActivityManager `ANR in <process>` and WindowManager `ANR in Window{… <package>/…}`, the form Android 16 writes; one event's two lines, the same app within 30 s, are listed once, as the crash watch counts them), the app's process ids from `Start proc` and `Process: …, PID:` lines and iOS process names), built once per file and cached with the run's archive caches; it seeks to the block before the first that reaches the window's start and stops once 64 placed lines in a row are more than 60 s of log time past its end. A line placed more than 10 minutes (plus the clock error) outside its session's time (a reset device clock) is not placed, so it neither moves the seek nor ends a window. A window that starts where lines were left out begins with the marker line (also when the window's end, or the read bound, comes before any line matches). Parameters: `log` (from 1, or the artifact name), `from_ms`/`to_ms` (run-relative) or `from_at`/`to_at` (Unix ms), `level`, `q` (256 bytes), `app_only`, `include_line` (a line the filters let through), `cursor`, `limit` (500, at most 2,000); a malformed one is a `400`. Retention is checked before an object-store log is fetched. A page reads at most 8 MiB of the file (`partial` with a cursor when a filter matched little) and 2 MiB of text; a line is cut at 64 KiB and invalid UTF-8 replaced. Admission is the drill-downs' (two per caller, `429` with `Retry-After`; a load past its deadline is a `503`). A logcat tag ends at the first `: ` (a tag may hold colons, as `WifiClientModeImpl[9154:wlan0]` does). iOS syslog lines parse (levels mapped to the logcat letters), but the observer does not read the iOS syslog yet. Lab: `TestRealAppiumKeepsDeviceLogAcrossForcedCrash` (opt-in) checks the log keeps a forced crash and places it within the test's time, and logs the clock (offset, error, round trip, source) for comparison.
- **No answer (MP7.2)**: a failed step whose last command got no usable answer carries `protocol_evidence.device_step.no_answer: true`: the connection failed, something other than a WebDriver server answered (a gateway page), Appium reported that it could not reach the device (its connection texts, for a dead WebDriverAgent too), or the command timed out after the server had been silent for 11 seconds or more in that step. After a shorter silence the observer asks the server for `GET /status` (at most 5 seconds, left out of the step's time) and marks the step only when that gets no usable answer either. Every Appium script requires generator feature `device_no_answer_v1`, so an older generator refuses it instead of leaving the mark out. A WebDriver error about the element or the command is an answer. Device SLAs read it: a virtual user whose last step has it lost its device, so its coverage counts to the end of the window.
- **Device timeline (MP4.2)**: whenever the step's device session has a recording open (video on or off; shakeouts too), each step's `protocol_evidence.device_step` also names its `recording` and its `step` in that recording, the keys the video index and screenshots use, so the report can open the video at the step exactly (older archives fall back to the step's start inside a segment's recorded span, marked approximate). A step whose command was sent also carries `sent_offset_ms`, the time from the step's start to its command being sent (element lookup, a launch's preparation); `ui_ms` and a launch's time count from there, so the lane starts those bars, and the per-window UI time, at `started_at + sent_offset_ms` (older archives: at `started_at`). `GET /api/v1/tests/{id}/archive/device/sessions/{session}/steps` (viewer; `pkg/api/archive_device_steps.go`) reads `transactions.jsonl` for one device observer VUser (`{session}` = the report's `device_sessions[].session_key` or `device_sessions_unopened[].session_key`: the VUser id, any id the engine's `int` holds with no sign or leading zero, a dot, and the group in unpadded base64url) and returns its steps sorted by start (generator clock, `clock: "generator"`; no device clock offset is recorded), the earliest 20,000 (`truncated`, `total`) with crash excerpts on the earliest 500 crashes (at most 500 are held while reading; one a later row displaced is read again), `failure_reason` when no row reached the device and none passed, and `unreadable_rows` for lines of the session's group that could not be decoded (skipped; lines of other groups are never decoded). It is admitted like an archive drill-down (two in flight per caller, 429 past that; a read past the materialization timeout is a retryable 503) and its result is cached per archive and session. When an Appium VUser's `Init` (which opens the device session) fails, other than by a run stop or ramp-down, the engine writes one failed row through the group's result sink (`action_name` "Device session", phase `init`, duration 0 as it is no latency sample, the scrubbed error ending with how long the open took, and the Appium server's host as its dependency target; `pkg/engine/device_session_init.go`) and counts it once in the run's metrics like a failed step; debug and calibration runs count the failure in their own iteration sink instead, and a failure at startup still fails the run. The report lists the Appium groups' VUsers that wrote rows but have no device session record, no successful row and no row with `device_step` evidence in `device_sessions_unopened` (`group`, `vuser_id`, `session_key`, first `failure_reason`, `steps`, `failed_steps`; at most 256, `device_sessions_unopened_omitted` counts the rest once each); an older archive's VUser that ran steps is not listed. The run report's Device area (`dashboard/src/components/deviceExperience/`, lazily loaded) draws one lane per device under the load graphs, an empty lane reading "No device session record" with its first error for each listed VUser (the wording is neutral because a dropped record looks the same) (and, for reports written before that list, one per Appium group with no session), and reads at most two lanes' steps at once; the desktop app loads a video segment into memory only when asked (Play from here or Load video). The live graph wall's Device tab (shown once a device has a CPU or memory series, and kept for the run whatever the time range) and the timeline's Device graphs read the history point's `device:<metric>:<label>` keys (`deviceHistorySeries.ts`). Limit: a lane is one (group, VUser); a VUser whose parallel branches drive devices of their own shows every branch's steps in one lane.
- **Device experience report section (MP7.1)**: `pkg/api/archive_device_experience.go` (rows) and `pkg/api/report_device_experience.go` (renderers). A run with at least one device session (opened or not, `device_sessions` or `device_sessions_unopened`) has `device_experience` in its report and the "Device experience" section in the Engineer and Audit profiles (after the browser sections) and every export: HTML, light HTML (its own Device tab), PDF, Word, PowerPoint and CSV; older archives have none and the section does not apply. Four tables: **Devices** (one per device observer VUser, named by its device label, with the group and VUser when another row shares it: status, provider, model, OS, app (id, version, build and where they came from), network profiles applied (at most 4), first to last step in the export's zone), **Device outcomes** (steps run and failed, crashes and not-responding events, evidence kept and left out by reason), **Step timings** (per device and step: runs, the failed ones among them, successful runs with no UI time, those among them whose screen was already there before the command (column **Already there** and CSV metric `ready_before_tap`, both only when the run has any), UI time P50/P90/P95 over successful runs — a launch step's is its launch time (`launch_ms`, decided from the launch evidence before the step's own `ui_ms`), leaving out, as the launch metrics do, a launch am waited out (`os_status`) and one from an unknown state on iOS (`not_counted`, warning `appium_launch_state_unknown`) — the share of judged runs within the group's response-time target with the target (a target that varied reads "not available: the target varied (lo–hi ms)"), and successful launches by the mode they counted as) and **Device resources** (per device label from `device_metrics`: samples, CPU average and maximum, memory maximum and growth (last minus first sample), battery drop, janky-frame share, and each metric's source and scope). Crashes are counted per device session (recording): the events a session's first row names, then what its observer's running totals grow by, so a renewal (the totals go on) and a parallel branch (its own totals, same VUser) are never counted twice; events found after the last step or between sessions are added from `device_metrics` when only that row used its devices; otherwise each device label of a row that shares one has its own remainder, the metrics' count on it less what the rows' steps counted on it (steps' events are counted by the label they ran on): the row takes it when no other row used that label and no device VUser past the report's device limit did (their labels are kept, at most 64; past that every label counts as possibly shared), else a note names it. A renewal on another device and parallel branches on other devices are named in the status and a note. A VUser's failures before its session reaches a device open no timing row until it does (a VUser that never gets one opens none). One chart per device (the first 20 devices to report a UI time) draws the slowest UI time per stretch of the run (not the mean, so a slow run beside a fast one in the same stretch shows; each step joins the stretch its time falls in, to the millisecond until a device has more than 2,048 bucketed times, then a wider bucket joins the stretch its slowest step ran in) against the active VUsers; a stretch with no step is a gap (a point alone is a dot), never 0 ms; the document charts have one axis, so the VUsers are scaled to put their peak at 90% of it, below the slowest UI time at the top, and the legend states their peak; the start and end times name the zone as the Devices table does (the IANA zone, or UTC), on the card too. A VUser past the 256 listed device sessions takes no timing row or chart. A VUser whose session never opened is in the device tables only, with its first error on one line, cut so that its status fits a report builder cell (512 bytes) in every format. A value with no source reads "not available" with the reason (app version and build: "app build not recorded" for a session record without them, "the app's version is not known" when no source named one; network: none recorded; crashes: detection was off, or on iOS the app was never seen in front (the session record's `crash_watch_reason`); not-responding events on iOS: "not measured on iOS"; a listed session whose VUser ended before its first step: no step ran), never blank or zero; in the HTML, PDF and Word a reason in a numeric column wraps only between words, and one repeated in neighbouring numeric cells is one cell across them. In the HTML and its PDF the name columns (device, step, model, OS, provider) wrap between words and at breaks added inside long names (after `_ - / .`, before a capital after a small letter, at least every 12 characters); the other columns may wrap anywhere, so the tables fit the printed page. Bounds: 512 device × step rows (the runs of later rows are counted, not timed), UI percentiles exact up to 256 runs per row then approximate (marked ≈); the PDF (also when Chromium prints the HTML) and the deck print the 50 slowest timing rows by P95, the HTML, Word and CSV exports every row; the light HTML tab shows the outcomes, resources and the slowest timing rows first and says how many lines it leaves out. The figures cover the whole run, also in a scoped report. A composed export links the kept videos and device logs to the artifact route for a requester with editor access while the evidence is kept; the server-only exports and the deck name the files. The report builder's card `card.device_experience` falls back to this section and its tables equal the section's CSV rows; the card shows the evidence counts and lists the kept files in an Evidence files table (the CSV's `evidence_files`: at most 12 names, fewer when the names and " and N more" would pass 512 bytes; it links none); the CSV's `percentile_quality` of a row with no percentiles is "not available" with the reason; past 200 timing rows it keeps the 200 slowest by UI P95; it captures the first 6 device charts with one note for the rest, and charts the report has no room for are one note, not one each; its notes are the section's in the section's order, which puts what the section leaves out before the crash remainders and the per-device notes. Seam: MP5.2's per-step network latency adds its columns to `DeviceExperienceTiming`, read from the same step rows.
- **Built-in transition SLA**: an Appium script whose resolved `config.transaction_sla` has no default threshold at any layer (script, scenario root row, group row, legacy scenario/group blankets) gets a built-in response-time policy from `dsl.ResolveScriptTransactionSLAPolicy`: default target `2000` ms (`dsl.BuiltinDeviceTransitionThresholdMs`), source `builtin`, required met share `95`% unless one is authored, marked `transitions_only` on the stored `resolved_transaction_sla`. The built-in default, and any authored entry that inherits it (a `required_met_pct` alone, a re-enable), judges only rows carrying `device_transition: true`, one screen change each; rows without it (the iteration, unsettled steps) and transaction blocks spanning several transitions (`device_transition: multiple`, whose time is a sum of screens rather than one) are ignored, not counted; give such a block its own `threshold_ms` to judge it. Entries with an authored `threshold_ms` judge every row except one tagged `device_transition: not_timed` (`protocol.DeviceRowNotTimed`), whose time no target, P95 goal or transaction rule on a duration metric judges: it stays in the counts, a failed one is an excluded error, and a transaction with no timed success is `not_evaluated` (its total less eligible less excluded is the count that was not timed) or, for the P95 goal, `not_timed`. Such a row is counted (attempts, errors, throughput) and its duration enters no distribution: no average, minimum, maximum or percentile of the run, a group, a transaction, an interval or a load stage, live (`not_timed` beside the count; generators leave it out before they send their histograms) or rebuilt from archived rows. Figures of which no row was timed are 0 with `percentile_quality: unavailable`, and every table, chart and export shows them as missing or "Not timed". A generator that predates the count sends such rows in its distribution. A baseline comparison of transactions leaves such a passed row out of its times, `samples` and `successes`; its throughput and error rate cover every attempt (`attempts`, set when it is more than `samples`), and so does their 100-sample gate, while the latency gates need timed samples; a transaction row that holds a step with `idle_wait_included` carries the mark, and its times are not judged when only one side has it; disabled entries are not judged. The shipped script copy carries no built-in target (the built-in default is omitted; inheriting entries ship their pass share only) and the generator assignment carries no scalar threshold but sets `device_transition_sla_builtin` (WorkAssignment field 56) when the stored policy is `transitions_only`: the engine and generator derive the built-in again from the copy (`dsl.NewTransactionSLAJudgeForScript`; on a generator `dsl.NewTransactionSLAJudgeForAssignedScript`, only when the assignment sets that field, so a newer generator under an older controller, which stores and archives no built-in, does not judge it live either), the archive builds the same judge from the stored policy (`dsl.NewTransactionSLAJudgeFromResolved`), and `apexctl` local runs resolve through the same function, so live counts, window series and the archived verdict agree. A group judged only by the built-in emits no unobserved default row, so a script with no per-step transactions (no `run_logic.auto_transactions: per_action` and no transaction blocks) judges nothing: the built-in alone is an acceptance criterion only through rows it judged (`ResolvedTransactionSLAPolicy.HasCriterionBeforeJudging`), so such a run's verdict stays "Not assessed", a finished run that started and whose shipped script can emit a non-iteration transaction (`dsl.ScriptCanEmitDeviceTransitionTransaction`, recorded past terminal compaction) still waits on its archive for the SLA answer (live rows and per-window counts do not survive every reload, so only the archive knows whether anything was judged) and answers `sla_incomplete` if the archive is never published, while a run that never started or can emit only its iteration does not wait; and its archived interval series (and any group or action selection the built-in judged nothing for, by the archive's result rows) report no SLA instead of 0/0; live, the engine snapshot and the generator window likewise leave fleet SLA counts unset while every judge has only the built-in (`TransactionSLAJudge.HasCriterionBeforeJudging`) and none has judged a sample yet, and report them (0/0 in a window with no transition) from the first judged sample on, and the archived window series match (a local archive copies the snapshots; a series that re-buckets archived transactions, a distributed archive's exact merge or a group or action selection, places each by its start, while live counts it in the window it completes, so a transition can fall in an earlier window than live shows it (earlier by up to the transition's duration, which can span several 1 s windows); such a series reports SLA from the first window holding a judged sample (met, missed or an excluded error) in its own bucketing, or from the first window with generator counts if that is earlier, which drops no judged sample and keeps the windows summing to the verdict; a distributed archive's non-exact merge keeps the generators' completion-window counts and reports SLA from the first window with generator counts; a group or action selection whose targets are all the built-in's starts at its own first judged sample, as a live group filter does, even when another group's authored SLA gives the run one from the start; a generator row without counts is a missing count only when it lists no groups, when a group with work in it has a criterion before judging, or when the row has attempts that no listed group shows, `remoteArchiveRowExpectsSLA`, since a generator publishes one group's window at a time); the run setup shows a "no per-step transactions" note instead of the built-in row for a group whose script can emit only its iteration (`TestGroup.no_device_transition_transactions`, read-side); for CI `require_sla` (controller and `apexctl ci`) the built-in counts as a script SLA (`dsl.ScriptHasTransactionSLATarget`). An authored default threshold replaces the built-in; `transactions["<name>"].disabled: true` drops one step. Clearing `default_threshold_ms` at an override layer (the field listed with no value) leaves no authored default, so for an Appium script it turns the built-in on; authoring a default or disabling a transaction are the ways to stop it. Generators advertise `device_transition_sla_v1`; placement and evacuation require it for a group whose stored policy is `transitions_only` (an older generator would judge nothing live); placement is the gate, since a generator's own staging check covers protocol capabilities only. A stored Appium test created before the built-in, with no stored policy or one with no default threshold (per-transaction targets only), adopts it when restored before it starts (`dsl.ApplyDeviceTransitionSLABuiltin`, the same step `ResolveScriptTransactionSLAPolicy` ends with), and its shipped copy's `transaction_sla` is folded again from that policy (the old fold dropped entries with only a pass share, so generators would have judged them at 95 %); a test that started keeps its stored policy and copy. Entries that inherit the built-in's target (a pass share or re-enable alone) are, like the built-in default, never reported "not observed" and are no acceptance criterion until they judge a transition. Authors should give launch transactions an explicit target (launches often exceed 2 s) and lower `default_required_met_pct` for short observer runs with few samples. Non-Appium scripts are unaffected.
- **Element readiness**: `appium_tap` and `appium_type` retry an element the server reports present but not ready (`invalid element state`, `element not interactable`, `element click intercepted`, `stale element reference`), finding it again, within the step's element timeout; a real Android search field refuses text while it opens.
- **Failure classes**: failed steps carry no status code, so `engine.ClassifyError` classes them by message. An element, text or readiness wait that runs out, or a command deadline, is `timeout`; an unreachable server is `connection`; a session that can take no more commands is `session_lost` (the server no longer knows it, `invalid session id`, or its UiAutomator2 instrumentation died, which a real Appium reports as `unknown error ... instrumentation process is not running`, or WebDriverAgent stopped answering on iOS); a message about an expected value or validation is `assertion`; anything else is `other`. A `retry_on: ["5xx"]` policy therefore never retries an Appium step; `retry_on` accepts `429`, `5xx`, `timeout` and `network`, so use `timeout` or `network`.
- **Session renewal**: a `session_lost` step ends its iteration. The protocol implements `protocol.SessionRenewer`: before the next iteration the engine opens a new session (deleting first one the server still holds) and reruns the script's init steps, as for a renewed browser session. A renewal that fails is recorded as a `session_lost` error on a `session renewal` result and the iteration is skipped; later attempts wait 5 s after the first failure, doubling to at most 2 minutes. Init that fails after a renewal (an app still starting, or the session lost again) records its failed steps and skips the iteration; init runs again before the next one, after 5 s. A skipped iteration counts toward `iterations` and uses its data row, as a live-table skip does. Debug replays renew and rerun init too, but stop when either fails. A session lost during the first init ends the VUser, as any init failure does. A source transaction a lost session (or a failed init rerun) left open ends failed ("the device session ended") before the renewal, so the next iteration can open it again.
- **Server redirects**: followed at most 5 times, only over `http`/`https`, never from `https` to `http` (Go would resend the hub credentials to the same host in clear text), and only to hosts the runtime target policy allows. A proxy from the environment is held to the same policy. CI target admission includes the server's host (`config.appium.server_url`, with any user info removed).
- **Real-server qualification**: `TestRealAppiumObserverDrivesSettings` (and `TestRealAppiumReadsTheAppBuild` for the installed app version, `TestRealAppiumColdLaunch` for launch timing, `TestRealAppiumDetectsForcedCrash` for crash detection with `am crash` on Contacts, and `TestRealAppiumTwoDevicesRunInParallel` for a device list, which also needs `APEXLOAD_APPIUM_SECOND_UDID`) runs against a real Appium server and Android emulator when `APEXLOAD_APPIUM_SERVER_URL` is set (listed with the other opt-in suites in `docs/qa/TEST_PROGRAM.md`).

### Evidence And Benchmarks

- Benchmark artifact: [PERFORMANCE_BENCHMARKS.md](PERFORMANCE_BENCHMARKS.md#browser-benchmark-artifacts)
- Benchmark runbook: [PERFORMANCE_BENCHMARKS.md](PERFORMANCE_BENCHMARKS.md#browser-benchmark-runbook)
- Opt-in harness:

```bash
APEXLOAD_BROWSER_BENCHMARKS=1 go test ./pkg/protocol/browser -run '^$' -bench 'BenchmarkBrowser' -benchmem -count 5
```

Update density guidance only when repeated controlled runs justify it.


## Broker and messaging support

Status: Current

APEX Load supports messaging workloads through compiled protocol packages and
build-tag-gated real adapters. The default build keeps broker execution safe for
local validation by using in-memory mocks or fail-fast availability gates.

### Current Support Summary

| Platform | Import | Runtime | Notes |
| --- | --- | --- | --- |
| JMS family | Partial | Mock/default; Solace and Azure Service Bus real adapters are build-tag gated | IBM MQ is mock-only; non-mock scripts fail validation and initialization. Generic acknowledgement/transaction actions are mock-only. |
| Apache Kafka | Partial | Mock/default; real franz-go adapter behind `-tags kafka_real` | Includes produce/consume/request-reply, real seek for owned polled partitions, consumer-offset transactions and Event Hubs Kafka-endpoint profile guidance. `config.kafka.compression` defaults to `none` (uncompressed batches, as the Java producer sends); the real adapter previously sent snappy batches when it was unset or `none`, so scripts that relied on that must set `compression: snappy`. Full consume-transform-produce transaction and failover certification remains open. |
| Azure Event Hubs | Partial | Mock/default; native AMQP adapter behind `-tags eventhubs_real` | Producer/observer, AAD processor ownership/checkpoints with resource admission and bounded progress evidence, plus fixed-partition exclusive consumers. Strict processor pause confirms actual receive/tail/checkpoint quiescence; recovery and live Azure qualification remain open. |
| AsyncAPI import | Partial | Generates Kafka/Event Hubs or review drafts depending on bindings and adapter availability | Unsupported bindings remain review-only rather than pretending to execute. |

Real broker adapters are intentionally opt-in so standard binaries remain
deterministic and fail closed when live broker dependencies are unavailable.

### Build Tags

| Tag | Enables |
| --- | --- |
| `kafka_real` | Real Kafka / Event Hubs Kafka-endpoint transport |
| `jms_solace_real` | Real Solace JMS-over-AMQP transport |
| `jms_servicebus_real` | Real Azure Service Bus adapter |
| `eventhubs_real` | Native Azure Event Hubs AMQP adapter |

### Results And Telemetry

Messaging results report protocol-neutral throughput, message latency, consumer
lag where supported, payload sizing, and reliability counters when adapters
populate them. Deeper broker-native parity remains uneven by provider, especially
for offset/queue-depth semantics, DLQ/retry details, transactions, and
provider-specific management-plane probes.

The optional messaging management evidence contract is separate from load action results. It preserves exact decimal positions/populations, unavailable inventory, source identity and collection ownership through run artifacts and a dedicated archive sidecar. The foundation registered no provider; the subsequent Kafka slice supplies the executable `kafka-offsets` reader with explicit TLS trust, numeric routes and pinned SASL identities. Capability responses distinguish contract availability from the actual registered pack list; the executable Service Bus `servicebus-runtime` reader uses fixed approved HTTPS entity descriptions, and the `solace-semp` reader polls exact individual queue/topic-endpoint depths under pinned Basic identity and durable provider-session quarantine. Its compiled reader and controlled local tests are separate from pending live broker and restarted-source qualification. Service Bus collection, SQLite/API, full Go, targeted races and full dashboard checks pass in both auth profiles; PostgreSQL and live Azure qualification remain pending. The Apache Kafka 3.9.2 single-broker authentication/offset and open-transaction visibility fixture passed, as did the final browser workflows in both auth profiles. The full Go repository gate also passed; broader provider qualification remains pending. See [exact management evidence](MONITORING_AND_PREPARATION.md#exact-messaging-management-evidence).

Standalone Event Hubs processor progress now retains ownership generations, inventory, delivered/rejected/redelivered counts, checkpoint outcomes/timing/retry provenance and separate delivered/checkpoint/tail positions across live, history, archives, reports and bounded API/CLI reads. Sequences/backlog are exact decimal strings; provider offsets are opaque. Cumulative rows merge by latest revision, including idle/final evidence, instead of adding repeated snapshot populations.

Tail queries are disabled by default. Explicit `observe_partition_tail` adds bounded management traffic after Start at 10 seconds to 5 minutes (default 10 seconds), with provider and wire capability admission. Delivered/checkpoint lag is nullable and qualifies only complete same-generation observations within 30 source-monotonic seconds of per-row capture; transit and cross-host clocks remain unqualified. Missing/disabled/stale/fenced/unconfirmed evidence is unavailable, never zero. This does not change legacy transaction lag gates or claim live Azure acceptance. See the [Event Hubs guide](EVENT_HUBS_HOWTO.md#processor-progress-and-checkpoint-evidence) and [analysis workflow](MONITORING_AND_PREPARATION.md#event-hubs-processor-progress-analysis).

### Current Guidance

- Use mocks for local authoring and CI smoke validation.
- Use tagged controller/generator builds for live broker execution.
- Do not claim IBM MQ live execution until a real adapter is added.
- Keep unsupported AsyncAPI/JMS/MQ/MQTT bindings as review-only drafts with
  explicit notes.

### Detailed Planning References

The following files are retained for deeper implementation history and parity
work:

- [Web/API execution matrix](PROTOCOL_SUPPORT.md#webapi-execution-support-matrix)

### JMS sidecar

Source note: consolidated 2026-09-24 from the former `JMS_SIDECAR.md`.

The `jms-solace` protocol can delegate messaging to an external, operator-owned
sidecar process. Scripts may *select* the sidecar adapter
(`jms_properties.adapter: "sidecar"`), but they can never supply the command —
a script is user-controlled JSON, so honouring a script-supplied command would
be arbitrary code execution on a generator.

#### Operator environment

| Variable | Required | Meaning |
| --- | --- | --- |
| `APEXLOAD_JMS_SIDECAR_COMMAND` | yes | Command line for the sidecar. Split on whitespace; no shell is involved. |
| `APEXLOAD_JMS_SIDECAR_MAX_PROCESSES` | no | Concurrent sidecar process ceiling (default 25, hard cap 1024). |
| `APEXLOAD_JMS_SIDECAR_PERSISTENT` | no | `1`/`true`/`yes`/`on` enables the pooled long-lived transport described below. Anything else keeps the default. |

Sidecar processes always run with a scrubbed environment (see
`pkg/internal/subprocessguard`), and the adapter refuses to start one at all if
ambient platform credentials are visible in the parent environment.

#### Default transport: one process per action

The adapter forks the command, writes a single JSON request object on stdin,
reads a single JSON response object from stdout, and lets the process exit.
stdout and stderr are each capped at 256 KiB.

This is simple and isolated, but it forks once per messaging action, which does
not hold up at load-test VUser counts.

#### Pooled transport (opt-in)

With `APEXLOAD_JMS_SIDECAR_PERSISTENT=1` the adapter keeps sidecar processes
alive and reuses them across actions. Enable it only if your sidecar binary
implements the contract below.

**Wire contract** — newline-delimited JSON, one request object per line:

- Read request lines from stdin until EOF, then exit. Exiting on stdin EOF is
  what makes the sidecar orphan-safe: if the generator dies, the OS closes the
  pipe and the sidecar terminates.
- Every request carries a non-empty `"id"`. Echo that exact `"id"` on the
  matching response line. A missing or mismatched `"id"` is treated as a
  desynchronised stream: the process is killed and dropped from the pool.
- Write exactly one response line per request line, in order.
- A response carrying `"error"` is an application-level rejection. The process
  is considered healthy and stays pooled.

**Pool behaviour**

- One pool per (command, broker configuration) pair, so a pooled process only
  ever sees one configuration.
- `APEXLOAD_JMS_SIDECAR_MAX_PROCESSES` bounds in-flight requests *and* sidecar
  processes in service. The two are enforced separately: a finished request
  releases its concurrency slot while its process stays alive parked in the
  pool, so before forking a replacement the adapter *claims* a slot in the
  process budget, retiring parked processes from any pool until one frees up.
  The claim is atomic, so concurrent actions on different pools cannot all fork
  against the same free slot. The ceiling is global, not per pool, so a test
  whose groups use different broker configurations still fits in the process
  budget you sized for the generator.
- Two bounded exceptions to that ceiling, both deliberate. A retired sidecar
  gives its slot back when the adapter decides to end it, not when the child has
  finished exiting: a sidecar that ignores the "exit on stdin EOF" contract can
  therefore linger for up to its 2-second kill grace beyond the ceiling. Waiting
  for it instead would stall a VUser action and corrupt the response time the
  run is measuring. And if every live sidecar is busy serving a request, the
  fork proceeds anyway — those processes are already bounded by the same
  variable acting as the in-flight limit, and blocking would deadlock the
  action. Size generator memory with a little headroom above the ceiling
  accordingly.
- A process is checked out exclusively for one request, so requests never
  interleave on a single pipe.
- Idle processes are reaped after 60 seconds.
- Any transport-level fault (decode failure, id mismatch, oversized output,
  EOF, timeout) kills and discards the process rather than reusing a pipe of
  unknown state.
- The 256 KiB stdout/stderr caps are charged per request, not per process
  lifetime, so ordinary per-action logging never accumulates its way into a
  failed action. Because the OS delivers a sidecar's stderr asynchronously, a
  request that floods stderr just past the cap is occasionally reported against
  the following request instead of its own; it is never silently dropped.
- The `teardown` operation retires the process it ran on instead of returning
  it to the pool, matching the one-shot behaviour where teardown always ended a
  process.

**Known limitation**: there is no run-scoped shutdown hook wired into the
engine yet, so pooled processes are reclaimed by the idle reaper (or by
generator exit) rather than at the exact end of a run.

### JMeter messaging fidelity

Source note: consolidated 2026-09-24 from the former `JMETER_MESSAGING_FIDELITY.md` (Kafka / Event Hubs import preservation).

**Current status: native draft preservation is implemented; strict replay is blocked. The complete runtime/repair plan is not implemented.**

The importer recognizes DI-KafkaMeter producer/configuration classes and PNOP Event Hubs samplers with string messages. A plan containing the three producers in the synthetic fixture becomes three native drafts and one concurrent scenario. The disabled CSV and disabled producers remain disabled.

The fixture preserves 100/50/50 threads, one-second thread ramps, 300-second linear ramps from 1 to 84/42/42 samples per second, and 3,600-second plateaus. The scenario lasts 3,900 seconds. Integrating the schedules gives 630,450 planned samples, assuming one message per sampler and sufficient available threads. This is not a guarantee of successful sends and does not rewrite the workload to 600,000.

#### Implemented

- Source identities use the original plan digest plus XML byte offsets. Samplers on the same line remain distinct. Scenario groups bind by source identity rather than filtered array position.
- Kafka configuration resolves by source scope and producer variable. `extraConfigs` override base settings; both views are retained. String payload bytes, explicit partitions, and authored empty keys are retained. Native Kafka distinguishes empty from null keys. In the pinned DI compatibility mode an authored empty string becomes a null wire key, matching the plugin; whitespace-only keys remain nonempty. Import provenance is excluded from Kafka wire headers.
- Event Hubs message lists remain one sampler draft. Multiple messages are retained together and explicitly blocked pending batch runtime support. HTTP Header Manager entries are marked ineffective and never converted into messaging properties automatically.
- Counter/random declarations retain source scope, iteration update, bounds, wrap, and seed. A session-owned shared sequence pool and Java 48-bit generator are implemented behind the execution gate. Tests cover concurrent wrapping, per-user/plan/run isolation and 600 JDK 17 oracle values; full lifecycle iteration timing remains unverified.
- Sampler schedules retain segment rates, duration, scope identities, and action references. They are distinct from thread ramps and iteration pacing. They are persisted with scripts; the saved scenario retains source-engine affinity and schedule duration. Schedule/identity mismatches are rejected on import save.
- Bounded Java date formatting handles single-`S` minimum-width milliseconds, quoted literals, UTC offsets and explicit timezones. Unsupported patterns are rejected. The supplied two-evaluation timestamp remains two evaluations unless a supported explicit repair changes it.
- Accounting separates enabled/disabled workload samplers, converted/blocked workloads, configuration contributors, and reporting elements. Unknown sampler variants retain blocked drafts instead of disappearing with their groups.
- JAAS parsing accepts a bounded set of options and never loads uploaded Java classes. Nonstandard option names, malformed/unknown options, unsupported serializers/callbacks/configuration, unresolved variables and missing credentials retain source-linked blockers.
- East/west Event Hubs bindings are distinct, and literal broker/messaging credentials in the plan are preserved directly in the converted draft and `source_review`.
- Preview shows three workload curves, planned samples, affinity, preserved Kafka overrides and explicit converted-versus-runnable status. Warnings include static data, unused counters, literal-Z assumptions, partition availability, View Results Tree and missing downstream verification.
- The pinned reference installation starts and loads the synthetic JMX (`scripts/README.md#jmeter-messaging-reference-baseline`). This is startup/formatter and deterministic parameter evidence only.

#### Execution boundary

`config.jmeter.profile = "jmeter-messaging-v1"`, `config.sampler_schedules`, parameter scope/algorithm fields and `action.pacing_ids` are versioned preservation contracts. All imported actions carry durable execution blockers. Validation permits the structurally valid blocked drafts to be saved; removing their blockers fails validation. Engine admission independently rejects the pending compatibility contract even if metadata is stripped. Single-generator affinity is persisted and admission rejects it until the allocator/runtime supports it; it cannot silently fall back to distributed placement or restart after loss.

Existing scripts with none of these compatibility settings retain their existing defaults. Empty-versus-null Kafka key preservation is a targeted protocol correction.

#### Remaining implementation

1. Complete end-to-end iteration-update conformance for the implemented shared parameter pool; full virtual-clock throughput gating, scope sharing, schedule completion and pause behavior. The pinned timer uses per-second admission accounting and inclusive segment endpoints, so a generic token bucket is not an equivalent replacement.
2. Kafka shared producer lifecycle and PNOP per-sample producer lifecycle, sampled latency versus worker occupancy, batch sends, and failure cleanup traces.
3. Typed effective Kafka producer tuning, admission/buffering versus delivery timeouts, TLS bounds, generic explicit client-credentials OAuth and complete credential/disclosure integration. Effective-settings metadata does not imply runtime support.
4. Single-generator allocation, capacity/capability negotiation and older-generator rejection, without restart or counter replay after loss.
5. Atomic protected multi-script/scenario repair preview/apply: OAuth option normalization, credential binding, UTC timestamp replacement, trace-property repair and selected payload parameterization. The `messaging_repaired.jmx` fixture currently changes only OAuth option names; it deliberately retains masked credentials and other source behavior.
6. Reference lifecycle/rate/OAuth conformance, authorized live Kafka/Event Hubs validation, and full browser repair/secret-binding workflows. Strict parity stays unverified until these pass.

Do not clear compatibility blockers merely because credentials are bound or a warning was acknowledged. Do not enable the disabled CSV, add business assertions, transmit the ineffective Header Manager, or change message volume without explicit review.

#### Throughput calculation continuation

Implemented a session-owned, concurrency-safe admission calculation state using the pinned TST 2.6 per-second behavior. Definitions are copied, conflicting shared identities are rejected, separate source plans/runs cannot share permits, and unused capacity does not carry into later seconds. Java rate and delay oracle vectors match exactly (7,804 rate values and 448 delay values); full-duration virtual-clock tests cover both workload curves. The reference final endpoint is inclusive: schedule exhaustion is first observed at second 3,901. The nominal authored duration remains 3,900 seconds.

This is calculation conformance only. A component wait loop now applies multiple timers in source order, notifies registered waiters, tracks contention, and cleans up on cancellation; these behaviors have focused concurrent tests. The state was subsequently wired to pre-sampler execution and the engine's active pause clock (see the continuation below). Reference stop escalation and end-to-end timing still require verification. No compatibility blocker was removed.

#### Runtime continuation — not certified for strict replay

Implemented component contracts and behavior:

- Pre-sampler schedule admission before payload interpolation, shared within a multi-group source runtime. Group completion stops new actions while draining in-flight sends. Pause freezes the active schedule clock.
- Explicit producer lifecycle and sample-timing settings. Kafka producers are borrowed from a run-owned session and flushed/closed once; iteration resets and parallel branches retain that ownership. Event Hubs creates/sends/closes per sample, supports one sampled message list, and reports worker occupancy separately from sampled latency. Cleanup errors and panics have regression coverage.
- Kafka OAuth client credentials through the existing bounded OAuth implementation, with standard POST/Basic and the pinned Kafka 3.3.1 Basic wire format. Secret references participate in resolution, redaction, rebinding, protected import validation, and outbound token-endpoint discovery. Missing references never become literal credentials.
- Typed retries, linger, buffer, admission, delivery/request timeouts, and TLS bounds. Metadata/buffer admission is separate from acknowledgement waiting. Raw invalid source settings remain in a blocked draft instead of making the draft unsavable.
- All-or-nothing single-generator placement and a versioned distributed capability requirement. The requirement is intentionally **not advertised** as available. Generator-loss recovery refuses to reset/replay source state.
- Worker occupancy is carried in gRPC transaction metrics and JSON/Parquet archives.

A review found that Java Kafka `batch.size` is an allocation target while franz-go's batch maximum rejects oversized singleton records. The importer no longer translates these as equivalent; it preserves the source setting and adds `jmeter_kafka_batch_allocation_parity_unverified`.

Remaining delivery work:

1. Distributed assignments currently create independent engines per group. They need one shared source-session lifetime, cancellation boundary and coordinated start before affinity can enable strict execution.
2. Complete producer lifecycle/timing reference traces, Java batch/buffer allocation behavior, zero-admission-timeout semantics, and timer stop escalation. Local component tests do not certify these behaviors.
3. Extend protected repair preview/apply to the atomic three-script/scenario candidate, including context confirmation and the requested source corrections, with browser workflows.
4. Complete compatibility capability reporting, pause comparison marking, and fixed-population controls.
5. Finish repository/race/build-tag/browser validation on the final tree and add controlled-service conformance evidence.

The operator has no authorized Kafka/OAuth or Event Hubs endpoints available. Continue local implementation and reference tests; live-service conformance remains **unverified**, and no mock result clears that status.

Additional pinned evidence: the actual Kafka 3.3.1 callback matches seven HTTP wire-format vectors, including Java whitespace and form-encoding behavior. The actual DI sampler record builder matches four key/partition vectors without opening a broker connection. It converts an empty string to a null Kafka key and retains whitespace-only keys. The source's authored empty value remains visible in the draft.

Offline PNOP lifecycle evidence now executes the actual pinned sampler while substituting SDK transport methods and forbidding network access. Five cases cover repeated successful three-message samples, creation failure, send failure and close failure. They confirm per-sample producer ownership, success timing before close and zero completed sample time on creation/send failure. They also expose an outstanding difference: PNOP lets a close exception escape; APEX records a failed protocol result. Strict replay stays blocked. See `scripts/jmeter-reference/eventhubs-lifecycle-evidence.json` and its accompanying vectors; deterministic regeneration and changed-classpath rejection passed. This evidence does not certify actual Azure SDK or live-service behavior.

##### Distributed source ownership and atomic repair batches

The source-plan manifest and single-engine commit path now group all source
threads on one generator. Protected messaging previews can apply a complete
scripts-plus-scenario repair revision atomically. See
[the source-plan and repair contract](IMPORT_FIDELITY_AND_REPAIRS.md#jmeter-source-plan-execution-and-reviewed-batch-repairs) for fencing,
retry, storage and operator behavior. These additions do not remove the strict
compatibility gate or resolve the remaining protocol/live-conformance gaps.


## Java Vuser execution

APEX Load executes reviewed `java_vuser` scripts through an operator-enabled Java runner. The feature is disabled by default. Importing a script, or setting fields under `config.java_vuser`, cannot enable process execution or replace the operator's runner, harness, work directory, shared classpath, or process limit.

### Java selection

`jdk_selection` defaults to `internal`.

- Local internal resolution checks an explicitly configured direct `java`/`java.exe` launcher, `APEXLOAD_JAVA_VUSER_DEFAULT_JDK_HOME`, `JAVA_HOME`, `JRE_HOME`, and then `PATH`, in that order.
- Sidecar internal resolution uses the image's bundled JDK 21 unless the sidecar operator config supplies a default home.
- `specified` derives only `<jdk_home>/bin/java` or `java.exe` on the executor. The home and launcher are canonicalized, the launcher must be a regular executable, and a bounded `-version` probe must report Java 17 or newer. There is no fallback and no controller-side rewriting of platform-specific imported paths.

A specified home is a trusted raw executor path for reviewed Java code; there is no script JDK allowlist. Use a signed custom runner image or a read-only operator mount when additional JDKs are required.

#### Legacy Java opt-in

Some imported Vusers depend on middleware that only runs on Java 8. `APEXLOAD_JAVA_VUSER_ALLOW_LEGACY_JAVA=true` lowers the probe floor from Java 17 to Java 8 for both `internal` and `specified` resolution. It is read from the generator/controller process environment and can never be set from script DSL, so lowering the floor stays an operator decision about a specific deployment.

The floor is lowered, not removed: anything older than Java 8 is still rejected, and the rejection message names whichever floor applied. Because the version probe is the only content check between a script-supplied `jdk_home` and a forked JVM, enable this only where the executor's JDK paths are already controlled.

The opt-in alone is not sufficient. The shipped harness is compiled `javac --release 17` (class file major 61) and cannot load on a Java 8 JVM at all. Build the Java 8-targeted harness and point the runner at it:

```
make java-vuser-runner-legacy
export APEXLOAD_JAVA_VUSER_HARNESS_JAR=bin/java_vuser/apexload-java-vuser-runner-java8.jar
export APEXLOAD_JAVA_VUSER_ALLOW_LEGACY_JAVA=true
```

JDK resolution is cached for about 30 seconds, so a flag change takes effect on the next resolution rather than immediately.

### VM parameters and classpath

`additional_vm_parameters` is an array of exact JVM argv tokens. The dashboard represents it as one token per line. A token containing a space remains one token; APEX Load never invokes a shell and never expands command substitution, variables, or argument files.

Runtime validation limits count and size and rejects launcher takeover, classpath/module overrides, raw Xboot options, Java/native agents, custom system class loaders, terminal/dry-run options, command-triggering error handlers, reserved `-Dapexload.*` properties, template expressions, and properties whose names indicate credentials such as passwords, tokens, or secrets. JVM arguments are visible in operating-system process metadata, so secret references are deliberately left unresolved and rejected instead of being copied into the Java command line. Pass sensitive values through governed LR parameters/action data rather than `additional_vm_parameters`. Diagnostics identify only the token index and category, not its value.

Script classpath entries identify precompiled classes or JARs already present on the selected executor. Script entries precede operator shared entries. Every assigned executor verifies the referenced paths before assignment commit.

#### Attaching classpath JARs

An entry whose dependency is not pre-provisioned can instead have its JAR attached during import. Attached JARs are uploaded to the controller, keyed by content hash, and materialized on the runner's work directory at launch. Attaching or swapping a JAR changes what code runs, so it requires re-approval before the next launch.

The feature is fail-closed and needs both sides enabled:

- The dashboard shows the resolver panel by default; it can be turned off per browser via the `apexload.featureFlags.javaClasspathUpload` local-storage flag, or at build time via `VITE_APEXLOAD_JAVA_CLASSPATH_UPLOAD=false`.
- The controller must set `APEXLOAD_JAVA_VUSER_CLASSPATH_UPLOAD_ENABLED=true`. While it is unset the upload endpoint answers 404, attached assets are ignored at runtime, and behavior is identical to the operator-provisioned model above.
- A local (same-host) sidecar additionally needs `APEXLOAD_JAVA_VUSER_CLASSPATH_ASSET_DIR` pointing at the controller's import asset root.

Attached JARs are supported on a local runner only. A distributed run that carries them is blocked at launch (`java_vuser_classpath_asset_distributed_unsupported`); provision those dependencies on the executors instead.

#### Compiling the script source

VuGen compiles a Java Vuser's `.java` files before replay and puts the script directory on the classpath. An imported Java Vuser therefore gets an `apexload-script-classes.jar` entry first on its classpath, for its own compiled classes. While nothing is bound to that entry, a launch is blocked (`java_vuser_script_classes_missing`); remove the entry if every runner provides the classes another way. In the import review, **Compile source** on that entry compiles the reviewed `.java` files on the operator's Java runner (the loopback sidecar, or a contained child of the controller in local mode) and binds the jar to the entry like an attached one. **Drop or attach JAR** still accepts a jar built elsewhere.

- The compile uses the script's own Java runtime, as VuGen does: its JDK selection and home. When that runtime is a JRE, the operator's `APEXLOAD_JAVA_VUSER_COMPILER_JDK_HOME` (the same Java version or newer) compiles for it with `--release`, which hides JDK-internal classes such as `sun.misc`. The standard runner image ships JDK 21 (without the jmods only `jlink` uses), so it compiles for its own runtime.
- It compiles against the APEX `lr` API, the script's classpath (attached JARs included) and the operator's shared classpath. Entries the runner cannot provide are left out and listed with javac's errors, so you can see which JARs to attach.
- javac runs with annotation processing off, the one way it executes code from its classpath, under the runner's process containment and a two-minute deadline, one compile at a time. Source that is not valid UTF-8 is read as windows-1252, VuGen's encoding.
- The server keeps the import's complete `.java` files (by content hash, never served back) only while `APEXLOAD_JAVA_VUSER_CLASSPATH_UPLOAD_ENABLED` is on, and compiles only those files. The binding records the source manifest digest it was compiled from (`compiled_from`); saving verifies it against the server's record and the draft's own reviewed manifest, so a compiled jar cannot be passed off as another script's. Like any attached JAR, it requires approval before launch.

### Xboot and dedicated loading

`use_xbootclasspath` preserves the imported LoadRunner choice but does not pass an Xboot option to modern Java. Execution uses the ordinary classpath and records the stable modern-Xboot fallback warning/evidence.

With `dedicated_class_loader`, the system classpath contains only the harness. The harness creates a child `URLClassLoader` for the effective script-plus-shared classpath, uses it for class loading and the complete requested lifecycle, and sets and restores the thread context class loader (including the startup worker). Local and sidecar execution create one JVM, `Actions` instance, and loader for each VUser session, retain them across `init`, repeated `action` calls, and `end`, and close them during teardown. Java fields, static state inside that isolated loader, and `lr.save_*` parameters therefore survive between lifecycle calls for the same VUser. This is class-loading isolation inside the runner; it is not a security sandbox.

#### Operator AppCDS warmup

Operators can cut HotSpot Java 17+ startup and class-loading overhead by pointing `APEXLOAD_JAVA_VUSER_CDS_MANIFEST` at an immutable, operator-owned regular-file JSON manifest (`schema: "apexload.java-vuser-cds/v1"`, maximum `64 KiB`; `pkg/javarunner/cds.go`). Before launching a JVM, the runner verifies that the resolved runtime is HotSpot Java 17 or newer, that `additional_vm_parameters` passes no `-Xshare:*` flag, that `archive_path` resolves to an absolute read-only regular file (no write permission bits set), and that every SHA-256 digest in the manifest (`java_sha256`, `release_sha256`, `harness_sha256`, `archive_sha256`, and ordered `classpath_sha256`) matches the exact files on disk. Any mismatch fails closed with `operator_cds_manifest_invalid`; AppCDS paths can never be supplied or overridden from script DSL or wire APIs.

### End of a duration run

When a run's duration ends, Java VUsers with separate `init`, `action` and
`end` calls stop starting iterations, finish the call already in flight and
then run `end`, as LoadRunner does by default. Each iteration is one `action`
call, so this finishes the iteration. The wait is bounded by the longest Java
call timeout (`timeout_ms` on the action, else `config.java_vuser.action_timeout_ms`,
30 seconds by default); a call still running after that is cancelled and that
VUser's `end` does not run. An explicit stop cancels calls at once, and other
protocols keep stopping at the duration.

### Shared JVMs

By default each Java VUser gets its own JVM, so a runner holds at most
`APEXLOAD_JAVA_VUSER_MAX_PROCESSES` VUsers (25 by default). Set
`config.java_vuser.jvm_sharing` to `shared` to run many VUsers of one group in
each JVM instead; `config.java_vuser.vusers_per_jvm` can lower the runner's
VUsers per JVM. Each VUser still gets its own `Actions` instance, its own copy
of the classes in the jar that holds the target class, its own `lr` context and
its own lifecycle thread; libraries in the group's other jars load once per JVM.

Shared JVMs run only on a Linux sidecar runner whose operator enabled them
(`APEXLOAD_JAVA_VUSER_SHARED_JVM=true`, or the Helm chart's
`javaVuser.runner.sharedJVM` values) and that has the delegated cgroup v2
containment persistent lifecycles need (see Persistent process containment
below; the stock compose service and chart sidecar lack it). The runner image
ships the slot jars they load, and the runner sizes its JVM memory budget from
its container's memory limit unless the operator sets one. They apply to
scripts with exactly one `init`, `action` and `end` call on one target class,
string parameters, a closed workload and sequential run logic (an imported `[vuser_init, action, vuser_end]` sequence counts as sequential). The runner also requires Java 17 or 21, a
jar-only classpath and a clean native-code scan. When any of these does not
hold, the group runs with one JVM per VUser and the run reports the reason
(`apexctl run` prints it next to the results). An unexplained runner error, or
a failure after the runner accepted the group, stops the run instead of
changing modes. The run manifest's Java VMs entry shows each generator's
outcome: its shared JVM count, or the reason it used one JVM per VUser.

A scenario group can choose shared or dedicated JVMs, and the VUsers per JVM,
in its Java Env runtime overrides without re-approving the script. Changing
these settings on an approved script itself needs a new authoring approval, and
so does a group override into LoadRunner thread mode.

All of a group's VUsers are staged before the run starts, and a VUser's slot is
never reused, so a schedule cannot grow a shared group past its staged VUsers.

#### LoadRunner thread mode

`jvm_sharing: threads` runs VUsers the way LoadRunner does with Run Vuser as a
thread and no per-VUser class loader: libraries, their static state and their
native code load once per JVM, and only the jars holding the script's own
classes (the target class, or any class that calls the `lr` API) load per
VUser. A LoadRunner Java Vuser imported with `UseThreads=1` and without
`enable_CL_per_vuser=1` gets this setting. Because libraries load once, thread
mode admits what shared JVMs refuse: native code in libraries, Java 8 runtimes
under `APEXLOAD_JAVA_VUSER_ALLOW_LEGACY_JAVA`, library jars with up to 65,535
entries, and manifest `Class-Path` references that name no existing file (full
WebLogic client jars have both). The per-VUser jars keep every shared-JVM check.

As in LoadRunner, a VUser's exception fails only that VUser's call, reported
with the exception's class and message; a failed `init` ends that VUser without
its `end` call, and an `action` exception fails the iteration while the VUser
keeps running. One
VUser's crash or global change (system properties, a static initializer that
failed) reaches the other VUsers in its JVM.

The operator enables it on the runner with `APEXLOAD_JAVA_VUSER_THREAD_MODE=true`
in addition to shared JVMs (Helm: `javaVuser.runner.sharedJVM.threadMode`).
Elsewhere a threads group runs with one JVM per VUser and reports
`shared_jvm_loadrunner_threads_disabled`.

### Backends and preflight

`APEXLOAD_JAVA_VUSER_RUNNER_MODE` selects `local` (the backward-compatible default) or `sidecar`.

- Local mode rejects ambient credentials before any Java probe or fork, then starts the child with a small allowlisted environment. A non-Java legacy wrapper remains compatible only for scripts that use none of the new JVM settings.
- Sidecar mode uses the versioned `apexload-java-vuser-runner.v1` loopback HTTP contract with persistent session operations in addition to health, capability, validation, legacy one-shot execution, and cancellation endpoints. The generator container never forks Java. The sidecar owns one JVM session for each assigned Java VUser, accepts only script runtime settings and action data, owns operator configuration and process capacity, limits request/output sizes, and kills and reaps canceled, timed-out, or unusable JVMs.

Local runs preflight before starting VUsers. Distributed runs preflight during two-phase assignment staging, after secret resolution and before commit. Preflight verifies the backend contract, the `java_vuser_persistent_lifecycle_v1` and `java_vuser_session_frame_token_v1` capabilities, Java version, harness, VM tokens, effective classpath, unique target classes/methods, and available Java VUser capacity. The frame-token contract bootstraps a random session secret before the `Actions` class is loaded and derives each result token from that secret and the request ID; later request frames expose neither the secret nor the expected token. A failure aborts the assignment atomically; warnings use stable value-free codes. The configured process limit (25 by default) is the generator's maximum number of simultaneously persistent Java VUsers. A timed-out, canceled, or crashed session is reaped, marked unusable, and never silently restarted with lost state.

The same-pod sidecar is credential-minimized, not a hostile-code sandbox. Its deployment receives no generator gRPC credentials, service-account token, workload identity, or sensitive generator mounts, but it still shares the pod network and egress. Mutually untrusted scripts require a separate authenticated worker pool outside this contract.

### Persistent process containment

Combined Java imports use separate `init`, `action`, and `end` calls against one
long-lived JVM. That persistent lifecycle is advertised only when the runner can
atomically contain the JVM and every native descendant before user code starts:

- Windows uses a kill-on-close Job Object and supports the persistent lifecycle.
- Linux requires a writable, delegated cgroup v2 subtree, `cgroup.kill`, and an
  allowed `clone3` cgroup-fd launch. A typical host-native systemd service must
  be deliberately configured with cgroup delegation (for example,
  `Delegate=yes`) and run in the delegated subtree. Availability is proven by a
  real start-and-kill probe; the runner fails closed if delegation, the kernel
  primitive, permissions, or the syscall policy is missing.
- Darwin and the other supported Unix build targets have no equivalent
  ownership primitive in this implementation. Polling process ancestry is used
  only for backward-compatible one-shot cleanup and is never advertised as
  persistent containment.

The stock non-privileged Helm, Kustomize, and Compose sidecars do **not** receive
a writable cgroup v2 delegation. They therefore advertise legacy
`full_lifecycle` execution only; a combined phase-lifecycle script is rejected
during sidecar capability preflight with `persistent_lifecycle_unavailable`
before a JVM session starts. A local Linux runner without the required
delegation fails its corresponding strong-containment gate with
`process_containment_unavailable`. The release container smoke test verifies
that honest capability boundary. Do not work around it with a privileged
container or a writable mount of the host cgroup hierarchy. Run persistent Java
VUsers on Windows or on a separately governed Linux runner with a narrowly
delegated subtree. Kubernetes installations need an operator-provided
containment integration; this repository intentionally does not ship a
privileged cgroup-mount manifest.

### Operator configuration

The relevant environment variables are:

- `APEXLOAD_JAVA_VUSER_RUNNER_ENABLED`
- `APEXLOAD_JAVA_VUSER_RUNNER_MODE`
- `APEXLOAD_JAVA_VUSER_RUNNER_URL`
- `APEXLOAD_JAVA_VUSER_RUNNER_AUTH_TOKEN`
- `APEXLOAD_JAVA_VUSER_RUNNER_COMMAND` (local/direct Java or legacy-wrapper compatibility)
- `APEXLOAD_JAVA_VUSER_DEFAULT_JDK_HOME`
- `APEXLOAD_JAVA_VUSER_ALLOW_LEGACY_JAVA` (lowers the Java floor from 17 to 8; requires the Java 8-targeted harness jar)
- `APEXLOAD_JAVA_VUSER_HARNESS_JAR`
- `APEXLOAD_JAVA_VUSER_CDS_MANIFEST` (path to an operator-owned `apexload.java-vuser-cds/v1` JSON manifest binding SHA-256 digests for HotSpot Java 17+ AppCDS archive warmup)
- `APEXLOAD_JAVA_VUSER_COMPILER_JDK_HOME` (JDK that compiles imported source when the script's runtime has no javac)
- `APEXLOAD_JAVA_VUSER_CLASSPATH`
- `APEXLOAD_JAVA_VUSER_CLASSPATH_UPLOAD_ENABLED` (honors user-uploaded classpath JARs; fail-closed when unset)
- `APEXLOAD_JAVA_VUSER_CLASSPATH_ASSET_DIR` (same-host import asset root a local sidecar reads uploaded JAR bytes from)
- `APEXLOAD_JAVA_VUSER_WORK_DIR`
- `APEXLOAD_JAVA_VUSER_MAX_PROCESSES`
- `APEXLOAD_JAVA_VUSER_SHARED_JVM` (runner sidecar, Linux only: enables shared JVMs, where many VUsers of one group share a JVM; see `docs/JAVA_SHARED_AND_PILOT_RUNTIME.md` for shared-JVM architecture and pilot operations, and `docs/JAVA_DEDICATED_BROKER_EXPERIMENTAL.md` for experimental dedicated mTLS broker execution)
- `APEXLOAD_JAVA_VUSER_THREAD_MODE` (runner sidecar, with shared JVMs: also admits LoadRunner thread mode, `jvm_sharing: threads`)
- `APEXLOAD_JAVA_VUSER_SHARED_JVM_VUSERS_PER_JVM` (default 250, 2–1,024), `APEXLOAD_JAVA_VUSER_SHARED_JVM_HEAP_MB` (default 1,024)
- `APEXLOAD_JAVA_VUSER_JVM_MEMORY_BUDGET_MB` (runner-wide JVM memory budget shared by shared and dedicated JVMs) and `APEXLOAD_JAVA_VUSER_DEDICATED_JVM_MEMORY_MB` (default 256)
- `APEXLOAD_JAVA_VUSER_SLOT_API_JAR`, `APEXLOAD_JAVA_VUSER_SLOT_SHIM_JAR` (default: `apexload-slot-api.jar` and `apexload-slot-shim.jar` beside the harness jar)

Helm, Kustomize, and Compose integrations are opt-in. The standard Java runner image contains JDK 21 and a Java 17-targeted harness. Operators can mount a read-only artifact volume or publish a signed custom runner image with approved precompiled classes/JARs.
The packaged sidecar sets `APEXLOAD_JAVA_VUSER_WORK_DIR=/tmp`; its root filesystem is read-only and `/tmp` is the bounded writable volume used by child JVMs.
Helm and Kustomize derive a per-pod sidecar authentication token from the pod UID and inject the same value into the generator and runner containers. Compose has no safe generated default: operators must provide one explicit token, which Compose passes unchanged to both services.

For the local Compose stack, service selection and Java-execution enablement
remain two explicit controls. Start both together with:

```bash
APEXLOAD_JAVA_VUSER_RUNNER_ENABLED=true \
APEXLOAD_JAVA_VUSER_RUNNER_AUTH_TOKEN='<operator-generated-random-token>' \
docker compose --profile java-vuser up
```

The profile adds the runner in the generator's network namespace so its HTTP
endpoint remains loopback-only. Omitting the environment opt-in keeps the
generator-side Java runtime disabled even if the sidecar service is started.
Omitting the authentication token keeps sidecar readiness false and protected
runner requests unavailable. This stock Compose profile is legacy
`full_lifecycle` only: it does not delegate a writable cgroup v2 subtree, so a
combined persistent Java import fails capability preflight with
`persistent_lifecycle_unavailable`.


## SAP GUI Runner Bridge Spec

### Status

This is a runner specification, not an implemented runtime. SAP GUI imports can produce a `sap_gui` DSL draft, but launch remains blocked with `external_runner_required` until a Windows runner bridge is deployed and entitled.

### Transport

SAP GUI execution uses the existing controller-to-generator gRPC control plane with runner registration extensions:

- `runner_class`: `windows_sap_gui_runner`
- `protocols`: `sap_gui`
- `os`: `windows`
- `sap_gui_client_version`
- `sap_gui_scripting_enabled`
- `desktop_session_capacity`

The controller schedules only `sap_gui` groups to generators advertising this runner class and a positive desktop session capacity.

### Execution Model

The runner implements the standard protocol lifecycle on Windows and drives SAP GUI through SAP GUI Scripting COM:

- `FindById` resolves DSL `target` control IDs such as `wnd[0]/usr/txtRSYST-BNAME`.
- `.Text`, `.Key`, `.Selected`, `.Press()`, and table/grid/tree methods perform typed DSL actions.
- `Session.Busy`, status bar changes, screen changes, and bounded polling implement `sapgui_sync`.
- Status bar text and control values feed assertions and protocol evidence.

Each VUser owns an isolated desktop session or an explicitly governed session slot. The runner must not multiplex unrelated tests into the same SAP GUI session.

### Capacity

Linux cgroup pod metrics do not describe Windows desktop session capacity. The Windows runner reports `desktop_session_capacity`, current active sessions, and SAP GUI client readiness. The default planning envelope is 25 VUsers per runner until customer-calibrated evidence supersedes it.

### Placement And Governance

Launch requires:

- `sap_gui_foundation` entitlement.
- `windows_sap_gui_runner` placement class.
- SAP GUI client installed and version reported.
- SAP GUI Scripting enabled on the client and server policy.
- Secret provisioning for `config.sapgui.password`.

Without these signals, preflight returns an `external_runner_required` conflict and direct launch is blocked.

### Evidence To Graduate

The SAP GUI profile can move from external-runner-required to executable only after:

- Representative import fixtures validate the typed DSL mapping.
- Runner smoke tests cover logon, set, press, grid/table/tree, sync, verify, and error handling.
- Capacity calibration publishes desktop session density evidence.
- Governance verifies entitlement, placement, and secret isolation.
