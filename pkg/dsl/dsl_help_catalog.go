package dsl

import (
	"maps"
	"slices"
	"strings"
)

// DSLKeywordHelp describes one structured JSON DSL keyword or field in a given
// structural scope (script root, config section, action, control flow,
// extractor, extractor scope, assertion, parameter, or data source).
type DSLKeywordHelp struct {
	Scope        string            `json:"scope"`
	Key          string            `json:"key"`
	Label        string            `json:"label"`
	Type         string            `json:"type"`
	Summary      string            `json:"summary"`
	WhatItDoes   string            `json:"what_it_does"`
	Implications string            `json:"implications,omitempty"`
	Example      string            `json:"example,omitempty"`
	OptionNotes  map[string]string `json:"option_notes,omitempty"`
}

// DSLTemplateHelp describes a `{{...}}` template namespace or built-in function
// evaluated during action execution.
type DSLTemplateHelp struct {
	Key          string `json:"key"`
	Syntax       string `json:"syntax"`
	Category     string `json:"category"`
	Summary      string `json:"summary"`
	WhatItDoes   string `json:"what_it_does"`
	Implications string `json:"implications,omitempty"`
	Example      string `json:"example,omitempty"`
}

// HelpCatalogDoc is the complete contextual help documentation catalog served
// by GET /api/v1/dsl/help-catalog. Keeping prose in Go avoids bloating the
// embedded dashboard JavaScript bundle budget.
type HelpCatalogDoc struct {
	ConfigFields []ConfigFieldRichHelp `json:"config_fields"`
	Keywords     []DSLKeywordHelp      `json:"keywords"`
	Templates    []DSLTemplateHelp     `json:"templates"`
}

var canonicalDSLKeywords = func() []DSLKeywordHelp {
	core := []DSLKeywordHelp{
		// --- script root ---
		{
			Scope:        "script",
			Key:          "id",
			Label:        "Script ID",
			Type:         "string",
			Summary:      "Controller-assigned unique identifier for this script resource.",
			WhatItDoes:   "Uniquely identifies the stored script revision in the controller database, archives, and API routes.",
			Implications: "Read-only once created; omit or leave empty when drafting new imports until saved.",
			Example:      `"id": "checkout-api-v1"`,
		},
		{
			Scope:        "script",
			Key:          "ref_key",
			Label:        "Reference Key",
			Type:         "string",
			Summary:      "Human-readable, environment-stable slug used to reference the script across CI pipelines.",
			WhatItDoes:   "Provides a human-friendly alias that remains stable even when importing or cloning scripts across environments.",
			Implications: "Useful for GitOps and `apexctl` runs targeting scripts without environment-specific UUIDs.",
		},
		{
			Scope:        "script",
			Key:          "name",
			Label:        "Script Name",
			Type:         "string",
			Summary:      "Display name of the performance test script.",
			WhatItDoes:   "Appears in the dashboard Scripts library, Scenario plans, test execution charts, and archived run reports.",
			Implications: "Required on valid scripts; rename safely without breaking existing action IDs.",
			Example:      `"name": "Checkout API Flow"`,
		},
		{
			Scope:        "script",
			Key:          "version",
			Label:        "DSL Schema Version",
			Type:         "string",
			Summary:      "Schema version of this APEX Load script JSON document.",
			WhatItDoes:   "Identifies the JSON DSL specification version expected during parsing and schema migrations.",
			Implications: "Usually `\"1.0\"`; changing it manually to an unsupported value fails script validation.",
			Example:      `"version": "1.0"`,
		},
		{
			Scope:        "script",
			Key:          "protocol",
			Label:        "Protocol",
			Type:         "enum",
			Summary:      "Primary protocol family executed by this script's VUsers.",
			WhatItDoes:   "Selects the protocol adapter compiled into APEX Load generators (`http`, `browser`, `kafka`, `grpc`, `soap`, `database`, `jms-*`, etc.) and determines valid `config.*` sections and action types.",
			Implications: "Changing `protocol` alters which runtime settings, actions, and extractors validate cleanly.",
			OptionNotes: map[string]string{
				"http":           "High-scale goroutine HTTP/1.1, HTTP/2, and HTTP/3 protocol load generation.",
				"soap":           "SOAP 1.1/1.2 XML services with WSDL import and WS-Security headers.",
				"java_http":      "HTTP transport carrying bounded base64-encoded Java serialized object envelopes.",
				"java_vuser":     "External governed Java VUser runner bridge (`APEXLOAD_JAVA_VUSER_*`).",
				"websocket":      "Persistent WebSocket connect, send, receive, and push-callback steps.",
				"grpc":           "Protobuf unary and streaming RPC calls over HTTP/2.",
				"jms-solace":     "Solace PubSub+ JMS queue and topic messaging (built-in AMQP or sidecar).",
				"jms-ibmmq":      "IBM MQ queue and topic messaging.",
				"jms-servicebus": "Azure Service Bus JMS messaging (opt-in real adapter via build tag).",
				"kafka":          "Kafka produce, consume, and request-reply flows (or Event Hubs Kafka surface).",
				"eventhubs":      "Native Azure Event Hubs producer and observer-probe AMQP flows.",
				"database":       "Parameterized SQL query/exec/transaction tests (PostgreSQL and SQLite).",
				"network":        "Low-level DNS, TCP, UDP, Winsock, FTP, SMTP, POP3, IMAP, and LDAP steps.",
				"browser":        "Playwright/Chromium real-browser replay, canary experience monitoring, and Web Vitals.",
				"appium":         "Appium WebDriver observer on one device, or on each device of a list, paired with load groups.",
				"sap_gui":        "Authorable/importable SAP GUI script coverage model (no runtime executor bundled).",
			},
		},
		{
			Scope:        "script",
			Key:          "goal_config",
			Label:        "Goal Configuration",
			Type:         "object",
			Summary:      "Default SLA thresholds, target TPS, error ceilings, and per-transaction SLA rules.",
			WhatItDoes:   "Stores script-level pass/fail objectives (`target_average_tps`, `p95_latency_ms`, `max_error_pct`, `transaction_rules`) inherited by quick runs or imported scenarios.",
			Implications: "Scenario definitions and CI runs can tighten or override script defaults at execution time.",
		},
		{
			Scope:        "script",
			Key:          "project_id",
			Label:        "Project ID",
			Type:         "string",
			Summary:      "Owning workspace project identifier.",
			WhatItDoes:   "Scopes access control, project secrets (`{{secret.*}}`), governed import assets, and object repositories to the script's project.",
			Implications: "Cross-project secret references or object repositories will not resolve.",
		},
		{
			Scope:      "script",
			Key:        "folder_id",
			Label:      "Folder ID",
			Type:       "string",
			Summary:    "Optional organization folder inside the project Scripts tree.",
			WhatItDoes: "Groups scripts hierarchically in the dashboard Explorer without changing runtime execution.",
		},
		{
			Scope:        "script",
			Key:          "generated_by",
			Label:        "Generated By",
			Type:         "string",
			Summary:      "Provenance marker naming the importer or generator that created this draft.",
			WhatItDoes:   "Records whether the script came from HAR, OpenAPI, LoadRunner, JMeter, k6, Bruno, or manual authoring.",
			Implications: "Helpful during import parity audits; does not alter replay semantics.",
		},
		{
			Scope:      "script",
			Key:        "generated_from",
			Label:      "Generated From",
			Type:       "string",
			Summary:    "Source artifact label (filename or bundle summary) used to synthesize the script.",
			WhatItDoes: "Provides traceability back to the original Swagger/OpenAPI spec, HAR capture, or archive.",
		},
		{
			Scope:        "script",
			Key:          "metadata",
			Label:        "Script Metadata",
			Type:         "object",
			Summary:      "Import provenance records (`import`) and controller-injected `runtime_policy` boundaries.",
			WhatItDoes:   "Preserves unresolved importer hints (`import.inputs`, `preserved`) alongside security boundaries (`runtime_policy.allowed_target_hosts`) enforced on generators.",
			Implications: "Controller execution replaces `runtime_policy` with authoritative project policy prior to launch.",
		},
		{
			Scope:        "script",
			Key:          "config",
			Label:        "Script Configuration",
			Type:         "object",
			Summary:      "Top-level runtime configuration object controlling targets, pacing, think time, transport, security, and logging.",
			WhatItDoes:   "Governs script-wide VUser behavior when scenario overrides do not replace a section or field.",
			Implications: "Inspect individual sub-keys under `config.*` in this help panel for option trade-offs and defaults.",
		},
		{
			Scope:        "script",
			Key:          "data_sources",
			Label:        "Data Sources",
			Type:         "array",
			Summary:      "Declared CSV, DAT, JSONL, or file assets bound into `{{data.<name>.<col>}}`, `{{file.<name>}}`, and data-backed parameters.",
			WhatItDoes:   "Supplies structured test data tables or binary/text files packaged and staged automatically across distributed load generators.",
			Implications: "Each entry needs a unique case-insensitive `name`, a `strategy`, and inline data, path, or governed `storage_ref`.",
		},
		{
			Scope:        "script",
			Key:          "parameters",
			Label:        "Parameters",
			Type:         "array",
			Summary:      "Named dynamic generators (`{{param.<name>}}`) with explicit refresh cadence and allocation rules.",
			WhatItDoes:   "Defines typed runtime parameters (`file`, `list`, `counter`, `random_number`, `date_time`, `timestamp`, `uuid`, `vuser_id`, etc.) with VUser uniqueness and exhaustion behavior.",
			Implications: "Prefer `parameters` over raw `{{data.*}}` whenever you need `once` / `each_iteration` cadence or non-overlapping VUser row blocks.",
		},
		{
			Scope:        "script",
			Key:          "init",
			Label:        "Init Lifecycle Actions",
			Type:         "array",
			Summary:      "Steps executed once per VUser at startup before repeating `actions` iterations.",
			WhatItDoes:   "Ideal for one-time sign-in, token acquisition, WebSocket/gRPC handshake warmup, or seed data lookup per virtual user.",
			Implications: "If an `init` step fails with `continue_on_error` off, that VUser cannot proceed into `actions`.",
		},
		{
			Scope:        "script",
			Key:          "actions",
			Label:        "Main Action Sequence",
			Type:         "array",
			Summary:      "Ordered list of protocol, transaction, control-flow, and wait steps executed on every VUser iteration.",
			WhatItDoes:   "Forms the core user journey repeated according to `config.run_logic` and `config.pacing`.",
			Implications: "Unless `config.run_logic.blocks` overrides scheduling, VUsers execute this array top-to-bottom on each iteration.",
		},
		{
			Scope:        "script",
			Key:          "teardown",
			Label:        "Teardown Lifecycle Actions",
			Type:         "array",
			Summary:      "Cleanup steps executed once per VUser when the VUser stops.",
			WhatItDoes:   "Runs logout requests, resource deletes, or connection shutdown cleanly after iterations finish.",
			Implications: "Keep teardown steps idempotent and tolerant of partial state in case iterations stopped early.",
		},

		// --- config_section ---
		{Scope: "config_section", Key: "base_url", Label: "Base URL", Type: "string", Summary: "Default origin prepended to relative action targets.", WhatItDoes: "Combines scheme, host, and optional base path for relative endpoints like `/api/orders`.", Implications: "Changing `base_url` in a scenario override retargets every relative step uniformly."},
		{Scope: "config_section", Key: "native_services", Label: "Native Services", Type: "object", Summary: "Declared runtime service bindings such as `live_tables` required by script steps.", WhatItDoes: "Declares Live Table aliases used by the script so orchestration preflights validate table bindings.", Implications: "Populated automatically when `live_table` actions are authored."},
		{Scope: "config_section", Key: "jmeter", Label: "JMeter Compatibility", Type: "object", Summary: "Source compatibility metadata preserved from `.jmx` imports.", WhatItDoes: "Captures JMeter sample timing, producer lifecycle, and plan/group provenance.", Implications: "Review before running imported messaging scenarios against live brokers."},
		{Scope: "config_section", Key: "sampler_schedules", Label: "Sampler Schedules", Type: "array", Summary: "Shared rate-shaping definitions referenced by action `pacing_ids`.", WhatItDoes: "Permits individual actions or transaction blocks to follow independent RPS/delay schedules."},
		{Scope: "config_section", Key: "think_time", Label: "Think Time", Type: "object", Summary: "Global simulated user pause settings between actions.", WhatItDoes: "Controls the think-delay `type` (`none`, `recorded`, `fixed`, `random_percentage`, `gaussian`/`normal`, `uniform`, or `exponential`), scaling `multiplier`, caps (`limit_ms`), and `ignore`. A pause runs only after steps that set `think_time_after: true`."},
		{Scope: "config_section", Key: "pacing", Label: "Pacing & Rate Control", Type: "object", Summary: "Inter-iteration wait delays and open-workload arrival rate shaping.", WhatItDoes: "Configures fixed/random delays, iteration intervals, target `tps` arrival processes, and LLM token `quota` shaping."},
		{Scope: "config_section", Key: "http", Label: "HTTP Transport & Session", Type: "object", Summary: "HTTP version, connection pool, timeouts, TLS, proxy, auth, cookies, cache, and HTML resource settings.", WhatItDoes: "Governs HTTP/1.1, HTTP/2, HTTP/3 QUIC, redirects, headers, Aura checks, and W3C `traceparent` headers."},
		{Scope: "config_section", Key: "web_runtime", Label: "Web Runtime Policies", Type: "object", Summary: "LoadRunner Web HTTP/HTML runtime policies (download filters, WAN shaping, streaming, DFE chains, global content checks).", WhatItDoes: "Models browser WAN constraints, host allow/block resource filtering, multi-IP binding, and global response rules."},
		{Scope: "config_section", Key: "websocket", Label: "WebSocket Settings", Type: "object", Summary: "Origin, subprotocol, timeouts, message size ceiling, compression, and reconnect policy.", WhatItDoes: "Controls upgrade handshake headers and frame read/write behavior across `ws_*` actions."},
		{Scope: "config_section", Key: "grpc", Label: "gRPC Settings", Type: "object", Summary: "Compiled `.pb` descriptor files, reflection, `:authority`, metadata headers, TLS, and deadlines.", WhatItDoes: "Configures schema discovery and HTTP/2 transport behavior for `grpc_*` steps."},
		{Scope: "config_section", Key: "java_http", Label: "Java-over-HTTP Settings", Type: "object", Summary: "Bounded base64 Java serialization codec and regex response mapping settings.", WhatItDoes: "Configures Content-Type, response regex extractors, and evidence capture for `java_http` scripts."},
		{Scope: "config_section", Key: "java_vuser", Label: "Java VUser Settings", Type: "object", Summary: "JVM sharing, classpath/assets, VM flags, and action timeouts for external Java VUser runners.", WhatItDoes: "Execution stays gated by operator runner environment policy (`APEXLOAD_JAVA_VUSER_*`)."},
		{Scope: "config_section", Key: "soap", Label: "SOAP & WS-Security", Type: "object", Summary: "SOAP 1.1/1.2 version, XML namespaces, fault-failure policy, and WS-Security headers.", WhatItDoes: "Controls XML envelope generation and `wsse:UsernameToken` / `wsu:Timestamp` injection."},
		{Scope: "config_section", Key: "database", Label: "Database Connection Pool", Type: "object", Summary: "SQL driver (`postgres`/`sqlite`), DSN/secret ref, pool sizing, query timeout, row caps, and read-only safeguards.", WhatItDoes: "Prevents VUsers from overwhelming database connection limits during SQL load tests."},
		{Scope: "config_section", Key: "network", Label: "Network Subprotocol Settings", Type: "object", Summary: "Subprotocol selector (`dns`, `tcp`, `udp`, `ftp`, `smtp`, `ldap`, etc.), endpoint, TLS, and credentials.", WhatItDoes: "Provides shared connection defaults for `network_*` socket/application steps."},
		{Scope: "config_section", Key: "appium", Label: "Appium Mobile Observer", Type: "object", Summary: "Appium WebDriver server URL, capabilities, device list, session timeout, and element wait timeout.", WhatItDoes: "Configures mobile UI observation on one device, or on each device of a list, alongside background load."},
		{Scope: "config_section", Key: "browser", Label: "Real Browser (Playwright) Settings", Type: "object", Summary: "Chromium engine, viewport/device profile, cookies/cache, HAR/screenshot capture, Web Vitals, and observer session auth.", WhatItDoes: "Governs headless browser replay, experience canaries, and Salesforce EPT/JWT observer sessions."},
		{Scope: "config_section", Key: "browser_emulation", Label: "HTTP Browser Emulation", Type: "object", Summary: "User-Agent / Accept-Language synthesis and RFC HTTP cache/resource-download simulation for protocol-level HTTP VUsers.", WhatItDoes: "Lets lightweight Go goroutine HTTP VUsers simulate realistic browser caching and asset fetches without spawning Chromium."},
		{Scope: "config_section", Key: "sapgui", Label: "SAP GUI Import Metadata", Type: "object", Summary: "Imported SAP connection string, client, logon user, session behavior, and sync timeout.", WhatItDoes: "Retained for SAP script coverage review; runtime SAP GUI execution is not currently bundled."},
		{Scope: "config_section", Key: "jms", Label: "JMS Broker Settings", Type: "object", Summary: "Broker provider (`solace`, `servicebus`, `ibmmq`), connection URI, destination defaults, ack/delivery mode, TLS, and mock toggle.", WhatItDoes: "Shared messaging defaults across JMS produce, consume, and request-reply steps."},
		{Scope: "config_section", Key: "kafka", Label: "Kafka Client Settings", Type: "object", Summary: "Bootstrap brokers, Event Hubs profile, acks, idempotence, compression, Schema Registry serialization, SASL/OAuth, TLS, and mock toggle.", WhatItDoes: "Governs franz-go/mock Kafka producer & consumer execution."},
		{Scope: "config_section", Key: "eventhubs", Label: "Azure Event Hubs Settings", Type: "object", Summary: "Namespace, entity, SAS vs Azure AD auth, consumer mode (`observer`/`processor`/`exclusive`), start position, and mock toggle.", WhatItDoes: "Configures native AMQP Event Hubs producers and lag-tracking observers."},
		{Scope: "config_section", Key: "error_handling", Label: "Error Handling & Retries", Type: "object", Summary: "Failure continuation policy, retry counts/backoff/`Retry-After` handling, failure class filters, and error payload snapshots.", WhatItDoes: "Determines whether failed steps retry transiently, fail transactions, abort iterations, or retain evidence."},
		{Scope: "config_section", Key: "transaction_sla", Label: "Transaction SLAs", Type: "object", Summary: "Default and per-transaction response-time SLA targets, required pass shares, and default opt-outs.", WhatItDoes: "Evaluates successful transaction durations in live runs, window time series, archive passes, and verdicts with scenario and group override support."},
		{Scope: "config_section", Key: "results", Label: "Archive Results & Protocol Mix", Type: "object", Summary: "Message detail capture caps, promoted property analytics, CSV exports, and HTTP/3 fallback thresholds.", WhatItDoes: "Bounds captured payload archives and defines telemetry exports independent of `snapshot_on_error`."},
		{Scope: "config_section", Key: "run_logic", Label: "Run Logic & Workload Model", Type: "object", Summary: "Iteration caps, open vs closed workload model, automatic transaction wrapping, and weighted action blocks.", WhatItDoes: "Shapes how VUsers enter and schedule `init`, `actions` / `blocks`, and `teardown`."},
		{Scope: "config_section", Key: "observability", Label: "Observability Settings", Type: "object", Summary: "External Prometheus/JSON metric targets and async messaging W3C `traceparent` carrier policy.", WhatItDoes: "Extends run telemetry beyond built-in engine metrics."},
		{Scope: "config_section", Key: "log", Label: "Logging & Evidence Redaction", Type: "object", Summary: "Log verbosity (`disabled`, `standard`, `extended`), on-error ring buffering, byte limits, and credential redaction.", WhatItDoes: "Keeps generator CPU/disk overhead minimal under scale while still preserving rich failure diagnostics."},

		// --- action fields ---
		{
			Scope:        "action",
			Key:          "name",
			Label:        "Step Name",
			Type:         "string",
			Summary:      "Human-readable step identifier displayed in action metrics, traces, and reports.",
			WhatItDoes:   "Labels this action in execution timelines, debug step lists, error logs, and per-action metric breakdowns.",
			Implications: "Keep step names stable across script revisions so baseline/trend comparisons align cleanly; avoid embedding dynamic IDs or timestamps in `name`.",
			Example:      `"name": "POST Checkout Order"`,
		},
		{
			Scope:        "action",
			Key:          "type",
			Label:        "Action Operation Type",
			Type:         "enum",
			Summary:      "Canonical operation type from the APEX Load action catalog (e.g., `GET`, `POST`, `http_sequence`, `source_transaction`, `control_loop`, `browser_navigate`, `kafka_produce`).",
			WhatItDoes:   "Dispatches execution to a specific protocol or engine handler and determines which `target`, `params`, and validation rules apply.",
			Implications: "Refer to `GET /api/v1/dsl/actions` or select from the Operation dropdown to see required parameters for each type. HTTP request steps use the method name as the type; a think-time pause is a step's `think_time`, not a separate action type.",
			Example:      `"type": "POST"`,
		},
		{
			Scope:        "action",
			Key:          "pacing_ids",
			Label:        "Sampler Schedule IDs",
			Type:         "array",
			Summary:      "References one or more schedules in `config.sampler_schedules` shaping this step's rate.",
			WhatItDoes:   "Binds independent token-bucket/rate-shaping pacing rules specifically to this action.",
			Implications: "All referenced IDs should correspond to entries declared under `config.sampler_schedules`.",
		},
		{
			Scope:        "action",
			Key:          "method",
			Label:        "HTTP / Request Method",
			Type:         "string",
			Summary:      "HTTP method (`GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD`, `OPTIONS`) or protocol verb for this request.",
			WhatItDoes:   "Overrides the wire HTTP verb of an HTTP request step (whose type otherwise names the method), an `http_sequence` sub-request, or a SOAP / `java_http` call.",
			Implications: "Only safe/idempotent methods should be combined with automatic `error_handling` retries unless the API deduplicates requests.",
			Example:      `"method": "POST"`,
		},
		{
			Scope:        "action",
			Key:          "http_version",
			Label:        "Per-Step HTTP Version Override",
			Type:         "string",
			Summary:      "Optional HTTP protocol policy overriding `config.http.version` for this single action.",
			WhatItDoes:   "`auto` negotiates the version, `1.1` requires HTTP/1.1, `2` requires HTTP/2, `auto+h3` starts on TCP and upgrades to an advertised same-host HTTP/3 alternative, and `3` requires HTTP/3 over QUIC; script-wide transport defaults stay unchanged.",
			Implications: "Omit the key to inherit `config.http.version`; `null` and an empty string are invalid. Useful when one legacy endpoint rejects HTTP/2 or HTTP/3.",
			Example:      `"http_version": "1.1"`,
		},
		{
			Scope:        "action",
			Key:          "target",
			Label:        "Target Endpoint / URL / Transaction",
			Type:         "string",
			Summary:      "Primary target address: relative/absolute URL, gRPC method path, SQL query target, browser URL, or named transaction.",
			WhatItDoes:   "Supports `{{...}}` template interpolation; relative HTTP paths resolve against `config.base_url`.",
			Implications: "Keep hostnames dynamic with `{{env.*}}` / `config.base_url` when promoting scripts across QA and staging.",
			Example:      `"target": "/api/v1/orders/{{var.order_id}}"`,
		},
		{
			Scope:        "action",
			Key:          "selector",
			Label:        "DOM / Mobile Element Selector",
			Type:         "string",
			Summary:      "CSS, XPath, role, or text selector targeting a UI element on browser or Appium steps.",
			WhatItDoes:   "Locates the interactive element for clicks, form fills, selections, assertions, or waits.",
			Implications: "Prefer stable `data-testid` or ARIA role selectors over brittle deep CSS child paths; or bind `object_ref` for fallback self-healing.",
			Example:      `"selector": "[data-testid='submit-order']"`,
		},
		{
			Scope:        "action",
			Key:          "object_ref",
			Label:        "Object Repository Reference",
			Type:         "string",
			Summary:      "Logical UI object key (`\"loginButton\"` or `\"repoId:loginButton\"`) resolved from a project Object Repository.",
			WhatItDoes:   "Controller materializes the primary selector plus ranked fallback candidates before sending the script to generators so UI self-healing works across releases.",
			Implications: "Requires the referenced object to exist in the script's `project_id` repository.",
		},
		{
			Scope:        "action",
			Key:          "value",
			Label:        "Action Value / Text Input",
			Type:         "string",
			Summary:      "Step payload value — typed text in browser inputs, wait duration, log message text, or navigation key.",
			WhatItDoes:   "Supports `{{param.*}}`, `{{var.*}}`, `{{data.*}}`, `{{secret.*}}`, and `{{fn.*}}` templates.",
			Implications: "Pair `{{secret.*}}` references with masked/secret bindings when automating UI passwords.",
		},
		{
			Scope:        "action",
			Key:          "headers",
			Label:        "Request Headers Map",
			Type:         "map",
			Summary:      "Per-action HTTP/SOAP header map merged on top of `config.http.default_headers`.",
			WhatItDoes:   "Adds or overrides request headers for this specific step (for example `Authorization: Bearer {{var.token}}` or `Content-Type`).",
			Implications: "Use `header_list` instead if duplicate header names, exact capitalization, or wire insertion order matter.",
			Example:      `"headers": {"Authorization": "Bearer {{var.token}}", "Accept": "application/json"}`,
		},
		{
			Scope:        "action",
			Key:          "header_list",
			Label:        "Ordered Request Header List",
			Type:         "array",
			Summary:      "Ordered array of `{name, value, enabled?}` headers preserving exact casing, duplicates, and toggle state.",
			WhatItDoes:   "Allows disabling individual captured headers (`enabled: false`) or sending multi-value headers in strict order.",
			Implications: "Takes precedence over `headers` when exact wire formatting or disabled-header preservation is needed.",
		},
		{
			Scope:        "action",
			Key:          "body",
			Label:        "Request Body String",
			Type:         "string",
			Summary:      "Inline request body payload with `{{...}}` template substitution.",
			WhatItDoes:   "Sends JSON, form-urlencoded, XML, or plain-text payloads alongside `method`.",
			Implications: "Set `body_template_encoding: \"json\"` if interpolated variables inside JSON strings may contain quotes, newlines, or backslashes.",
			Example:      `"body": "{\"sku\":\"{{param.sku}}\",\"qty\":1}"`,
		},
		{
			Scope:        "action",
			Key:          "body_file",
			Label:        "Body File / Asset Reference",
			Type:         "string",
			Summary:      "Local file path (relative to the script directory) whose content becomes the request body.",
			WhatItDoes:   "Resolved only when a script is loaded from a local file (for example by `apexctl`): the file is read, confined to the script directory, and stored as the inline `body`.",
			Implications: "API saves and uploads refuse `body_file`; use `body`, or `{{file.<name>}}` inside `body` / `body_multipart`, there. It does not resolve templates such as `{{file.<name>}}`.",
		},
		{
			Scope:        "action",
			Key:          "body_encoding",
			Label:        "Request Body Encoding",
			Type:         "string",
			Summary:      "Declares encoding of `body` (`\"base64\"` for binary payloads or unset for UTF-8 text).",
			WhatItDoes:   "Instructs generators to base64-decode `body` before transmitting raw bytes over the wire (required for `java_http` or binary requests).",
			Implications: "Leave unset for standard JSON/XML/form payloads.",
		},
		{
			Scope:        "action",
			Key:          "body_template_encoding",
			Label:        "Body Template Escaping",
			Type:         "enum",
			Summary:      "Escaping strategy applied to substituted `{{...}}` values inside `body` (`\"\"` raw vs `\"json\"`).",
			WhatItDoes:   "When set to `\"json\"`, every interpolated template value inside a JSON body string is JSON-escaped automatically.",
			Implications: "Strongly recommended whenever extracted HTML/text strings or arbitrary user inputs are embedded inside JSON bodies to avoid malformed JSON syntax errors.",
			OptionNotes: map[string]string{
				"":     "Substitutes resolved values verbatim into `body`.",
				"json": "JSON-string-escapes quotes, backslashes, and control characters produced by templates inside `body`.",
			},
		},
		{
			Scope:        "action",
			Key:          "body_multipart",
			Label:        "Multipart Form Data Body",
			Type:         "object",
			Summary:      "Structured `multipart/form-data` payload (`{parts: [...]}`) serialized with an automatic boundary at replay.",
			WhatItDoes:   "Supports text form fields and file parts (backed by inline content or `{{file.*}}` data sources) without manually escaping multipart boundaries.",
			Implications: "Replaces `body` when present; generators set the appropriate `Content-Type: multipart/form-data; boundary=...` automatically.",
		},
		{
			Scope:        "action",
			Key:          "params",
			Label:        "Action Parameters Object",
			Type:         "object",
			Summary:      "Type-specific configuration map for the action (such as `params.requests`, `params.topic`, `params.operation`, `params.delay_ms`, `params.key`).",
			WhatItDoes:   "Carries fields defined by the action's entry in `ActionCatalog` (`GET /api/v1/dsl/actions`).",
			Implications: "Validation rejects unknown or malformed keys for strict cataloged actions.",
		},
		{
			Scope:        "action",
			Key:          "wait_for",
			Label:        "Pre/Post Browser Wait Condition",
			Type:         "object",
			Summary:      "Optional `{type, value, timeout_ms}` readiness wait before/after browser actions.",
			WhatItDoes:   "Waits for selector visibility, network idle, URL match, or DOM state before declaring a step complete.",
			Implications: "Reduces UI test flakiness under load without hardcoding static `wait` delays.",
		},
		{
			Scope:        "action",
			Key:          "sync",
			Label:        "Browser Post-Action Sync Policy",
			Type:         "object",
			Summary:      "Post-step DOM/network stabilization policy (`{type, value, timeout_ms, stable_ms}`).",
			WhatItDoes:   "Ensures dynamic SPA transitions or Lightning widgets settle (`stable_ms`) before closing a transaction timer.",
			Implications: "Set explicit timeouts so slow renders fail clearly rather than drifting transaction bounds.",
		},
		{
			Scope:        "action",
			Key:          "capture",
			Label:        "Browser Step Capture Options",
			Type:         "object",
			Summary:      "Per-step diagnostic capture overrides (`{screenshot, full_page, html}`).",
			WhatItDoes:   "Captures a viewport/full-page PNG or sanitized DOM HTML snapshot on this specific browser step.",
			Implications: "Keep selectively enabled on key checkpoints so artifact sizes remain manageable.",
		},
		{
			Scope:        "action",
			Key:          "metadata",
			Label:        "Action Metadata",
			Type:         "map",
			Summary:      "Non-executable provenance, HAR snapshot observations, import hints, and UI editor annotations.",
			WhatItDoes:   "Preserves original recorded status/HTTP version/correlation context without altering execution behavior.",
			Implications: "Safe to annotate; for analytics hierarchy grouping prefer typed `attribution`.",
		},
		{
			Scope:      "action",
			Key:        "attribution",
			Label:      "Analytics Attribution",
			Type:       "object",
			Summary:    "Typed reporting hierarchy (`{hierarchy_path, page_name}`) for grouping action telemetry.",
			WhatItDoes: "Organizes step metrics into logical pages or composite flows in analytics reports without modifying execution.",
		},
		{
			Scope:        "action",
			Key:          "extractors",
			Label:        "Dynamic Variable Extractors",
			Type:         "array",
			Summary:      "Rules extracting response values into per-VUser `{{var.<name>}}` variables for correlation.",
			WhatItDoes:   "Evaluates JSONPath, JMESPath, XPath, CSS, regex, boundary, or header rules after the step executes and binds matches for downstream steps.",
			Implications: "Set `on_miss: \"fail\"` on critical correlation extractors (CSRF tokens, order IDs) so missing values surface immediately at the producing step.",
		},
		{
			Scope:        "action",
			Key:          "assertions",
			Label:        "Response Assertions",
			Type:         "array",
			Summary:      "Validation checks verifying response status codes, headers, latency, regex captures, or response text.",
			WhatItDoes:   "Evaluated right after extractors or response receipt; any failing assertion marks the step failed.",
			Implications: "Explicit business-text assertions catch HTTP 200 \"soft error\" pages that status checks alone miss.",
		},
		{
			Scope:        "action",
			Key:          "think_time",
			Label:        "Per-Action Think Time",
			Type:         "object",
			Summary:      "Optional step-level delay (`mean_ms`, `min_ms`, `max_ms`, `force`) applied after this action when `think_time_after` is true.",
			WhatItDoes:   "Overrides script-wide default pause duration for this step while still obeying script `ignore`/`multiplier`/`limit_ms` unless `force: true`.",
			Implications: "The pause runs only when the step also sets `think_time_after: true`; without it the step does not pause at all. There is no pause before a step.",
		},
		{
			Scope:      "action",
			Key:        "think_time_after",
			Label:      "Apply Think Time After Step",
			Type:       "boolean",
			Summary:    "Turns on the think-time pause after this action completes; without it the step does not pause.",
			WhatItDoes: "Applies the step's `think_time`, or `config.think_time` when the step has none, after the action finishes. There is no pause before a step.",
		},
		{
			Scope:      "action",
			Key:        "control",
			Label:      "Control Flow Block",
			Type:       "object",
			Summary:    "Structured branching/looping configuration for `control_if`, `control_switch`, `control_loop`, and `control_parallel`.",
			WhatItDoes: "Holds branch predicates (`condition`), child `steps`, `else`, `cases`, `branches`, loop `count`/`for_each`, and safety bounds.",
		},
		{
			Scope:        "action",
			Key:          "auth",
			Label:        "Per-Action Authentication Override",
			Type:         "object",
			Summary:      "Overrides `config.http.auth` for this single request.",
			WhatItDoes:   "Applies step-specific Basic, Bearer, Digest, or NTLM/Negotiate credentials without overwriting other steps.",
			Implications: "Combine with `{{secret.*}}` so step-level overrides remain clean and redacted.",
		},
		{
			Scope:        "action",
			Key:          "timeout_ms",
			Label:        "Per-Action Timeout Override (ms)",
			Type:         "int",
			Summary:      "Overrides script `request_timeout_ms` (0–3,600,000 ms) for this action.",
			WhatItDoes:   "Tightens SLA timeouts for fast health probes or raises budgets for slow report-export endpoints without relaxing script defaults.",
			Implications: "0 or omitted inherits the protocol's script config timeout.",
		},
		{
			Scope:      "action",
			Key:        "max_redirects",
			Label:      "Per-Action Max Redirects Override",
			Type:       "int",
			Summary:    "Overrides `config.http.max_redirects` for this step (`-1` disables redirects cleanly; up to 50).",
			WhatItDoes: "Essential when one API step must capture the `302 Location` header directly (`max_redirects: -1`) while other steps follow redirects normally.",
		},
		{
			Scope:      "action",
			Key:        "soap",
			Label:      "Per-Action SOAP Settings",
			Type:       "object",
			Summary:    "Step-level SOAP envelope overrides (`{action, operation, body_mode}`).",
			WhatItDoes: "Sets `SOAPAction`, operation name, and whether `body` is `raw` XML or `generated` envelope.",
		},

		// --- control flow ---
		{Scope: "control", Key: "condition", Label: "Control Condition", Type: "object", Summary: "Boolean predicate (`{expr}` CEL or `{left, op, right}`) evaluated dynamically before entering a branch or loop.", WhatItDoes: "Drives `control_if`, `control_switch` cases, and condition-based `control_loop` iterations."},
		{Scope: "control", Key: "steps", Label: "Nested Branch Steps", Type: "array", Summary: "Nested array of child `Action` objects executed when the branch/loop runs.", WhatItDoes: "Supports nested control flow, extractors, assertions, and protocol steps."},
		{Scope: "control", Key: "else", Label: "Else Branch Steps", Type: "array", Summary: "Child actions executed in `control_if` when `condition` evaluates to false.", WhatItDoes: "Omit if no fallback actions are needed on false conditions."},
		{Scope: "control", Key: "cases", Label: "Switch Cases", Type: "array", Summary: "Ordered array of `{condition, steps}` branches evaluated top-to-bottom in `control_switch`.", WhatItDoes: "Only the first matching case executes; catch-all logic belongs in `default`."},
		{Scope: "control", Key: "default", Label: "Switch Default Steps", Type: "array", Summary: "Fallback action steps executed in `control_switch` when no case matches.", WhatItDoes: "Prevents silent no-ops on unexpected status/state values."},
		{Scope: "control", Key: "branches", Label: "Parallel Branches", Type: "array", Summary: "Named `{name, steps}` child workflows executed concurrently by `control_parallel`.", WhatItDoes: "Each branch receives an isolated state/extractor scope while respecting `concurrency` and `fail_fast`."},
		{Scope: "control", Key: "concurrency", Label: "Parallel Concurrency Limit", Type: "int", Summary: "Maximum simultaneously active child branches in `control_parallel` (default 4, max 16).", WhatItDoes: "Models browser parallel XHR/fetch fan-out without exceeding bounded worker pools."},
		{Scope: "control", Key: "fail_fast", Label: "Parallel Fail-Fast", Type: "boolean", Summary: "Cancels remaining sibling branches immediately when one branch in `control_parallel` fails.", WhatItDoes: "Speeds failure detection vs letting all parallel fan-out requests finish."},
		{Scope: "control", Key: "count", Label: "Fixed Loop Count", Type: "int", Summary: "Exact number of passes in `control_loop` (0 switches to condition/for_each mode).", WhatItDoes: "Repeats `steps` deterministically `count` times per VUser iteration."},
		{Scope: "control", Key: "max_iterations", Label: "Loop Safety Cap", Type: "int", Summary: "Hard upper guard on loop passes in `control_loop` (0 uses engine default).", WhatItDoes: "Prevents infinite polling loops if a backend never reaches terminal state."},
		{Scope: "control", Key: "for_each", Label: "For-Each Loop Source", Type: "object", Summary: "Iterates every row of a named data source (`{source, var, condition?}`), taking precedence over `count`/`condition`.", WhatItDoes: "Binds each row's columns under `{{var.<var>.<column>}}` without clobbering VUser `{{data.*}}` row selection."},
		{Scope: "control", Key: "do_while", Label: "Post-Test Loop (Do-While)", Type: "boolean", Summary: "Executes `control_loop` `steps` once *before* evaluating `condition` on condition-driven loops.", WhatItDoes: "Essential for poll-until-ready loops where the variable checked in `condition` is produced by the loop body itself."},
		{Scope: "control", Key: "expr", Label: "CEL Condition Expression", Type: "string", Summary: "CEL boolean expression taking precedence over `{left, op, right}`.", WhatItDoes: "Supports complex compound predicates over script variables cleanly."},
		{Scope: "control", Key: "left", Label: "Left Operand", Type: "string", Summary: "Template-expanded left side of `{left, op, right}` comparison.", WhatItDoes: "Typically holds `{{var.status}}` or `{{param.tier}}`."},
		{Scope: "control", Key: "op", Label: "Comparison Operator", Type: "enum", Summary: "Comparison predicate operator.", WhatItDoes: "Compares resolved `left` and `right` operands.", OptionNotes: map[string]string{
			"eq":           "Exact string equality (`1.0` does not equal `1`).",
			"ne":           "Not exact string equality.",
			"contains":     "Left substring contains right.",
			"not_contains": "Left does not contain right.",
			"gt":           "Numeric greater than.",
			"lt":           "Numeric less than.",
			"gte":          "Numeric greater than or equal to.",
			"lte":          "Numeric less than or equal to.",
			"exists":       "Left is truthy: anything except empty, `0`, `false`, `no`, `off`, `null`, or `nil`. An unset `{{var.x}}` stays the literal placeholder, which is truthy.",
			"not_exists":   "Left is falsy: empty, `0`, `false`, `no`, `off`, `null`, or `nil`. An unset `{{var.x}}` stays the literal placeholder, so this is false for it.",
		}},
		{Scope: "control", Key: "right", Label: "Right Operand", Type: "string", Summary: "Template-expanded comparison target value.", WhatItDoes: "Literal string/number or another `{{...}}` template; unused for `exists`/`not_exists`."},
		{Scope: "control", Key: "source", Label: "For-Each Data Source Name", Type: "string", Summary: "Name of a declared entry in `script.data_sources` iterated row-by-row.", WhatItDoes: "Reads all rows cleanly inside `for_each`."},
		{Scope: "control", Key: "var", Label: "For-Each Row Variable Prefix", Type: "string", Summary: "Variable prefix receiving each row's columns as `{{var.<var>.<column>}}`.", WhatItDoes: "Keeps row-iteration variables isolated from VUser-level `{{data.*}}` state."},

		// --- extractor ---
		{
			Scope:        "extractor",
			Key:          "name",
			Label:        "Extractor Variable Name",
			Type:         "string",
			Summary:      "Name under which extracted value(s) are saved in `{{var.<name>}}`.",
			WhatItDoes:   "Binds the match into the VUser's per-user variable map; in `mode: \"all\"` creates `{{var.<name>_1}}`..`{{var.<name>_N}}` plus `{{var.<name>_count}}`.",
			Implications: "Choose concise alphanumeric/underscore names so templates stay clear and debug correlation traces read cleanly.",
			Example:      `"name": "csrf_token"`,
		},
		{
			Scope:        "extractor",
			Key:          "source",
			Label:        "Extraction Response Surface",
			Type:         "enum",
			Summary:      "Part of the HTTP response searched by this extractor (`body`, `header`, `all`, `cookies`, `url`, or `status`).",
			WhatItDoes:   "Narrows matching to headers, response body, full HTTP response block, cookies, final URL, or status code.",
			Implications: "Determines which `type` matchers are permitted (e.g., `json_path` and `css` require `body`, while `header` and `cookies` accept `regex`/`boundary`).",
			OptionNotes: map[string]string{
				"":        "Defaults to `body` (the decoded HTTP response body).",
				"body":    "Searches the HTTP response body (supports JSONPath, JMESPath, XPath, CSS, regex, boundary, and SSE matchers).",
				"header":  "Searches normalized HTTP response headers.",
				"all":     "Searches response headers and body together (LoadRunner `web_reg_save_param` `Search=All` parity).",
				"cookies": "Searches `Set-Cookie` / response cookie headers.",
				"url":     "Extracts from the final resolved request URL after redirects.",
				"status":  "Extracts from the numeric HTTP status code.",
			},
		},
		{
			Scope:        "extractor",
			Key:          "type",
			Label:        "Extractor Matcher Type",
			Type:         "enum",
			Summary:      "Algorithm used to parse or locate the extracted value (`json_path`, `regex`, `boundary`, `xpath`, `css`, etc.).",
			WhatItDoes:   "Applies structured JSON/XML/DOM queries or pattern matching over the selected `source` (after optional `dfes` decoding).",
			Implications: "Prefer `json_path` / `jmespath` for JSON APIs and `boundary` or `regex` for arbitrary tokens; `regex_ordinal` extracts one specific 1-based match index (`mode: \"all\"` captures every match).",
			OptionNotes: map[string]string{
				"":              "Extracts the whole header/URL/status value when `source` is `header`, `url`, or `status`.",
				"header":        "Extracts a specific named response header cleanly.",
				"jsonpath":      "Evaluates a JSONPath query against JSON bodies.",
				"json_path":     "Alias for `jsonpath`; evaluates a JSONPath expression against JSON bodies.",
				"jmespath":      "Evaluates a JMESPath projection/filter expression against JSON bodies.",
				"css":           "Matches HTML elements via CSS selector.",
				"xpath":         "Evaluates an XPath query against XML or HTML responses.",
				"regex":         "Evaluates an RE2 regular expression and extracts capture group 1 (or full match).",
				"regex_count":   "Stores the integer match count instead of a captured string.",
				"regex_ordinal": "Extracts matched occurrence by index / ordinal (`web_reg_save_param_ex` parity).",
				"boundary":      "LoadRunner-style `LB`/`RB` delimiter search.",
				"sse_concat":    "Concatenates Server-Sent Events `data:` chunks (ideal for streaming LLM responses).",
				"sse_event":     "Extracts structured fields from matching Server-Sent Events.",
			},
		},
		{
			Scope:      "extractor",
			Key:        "expression",
			Label:      "Extractor Expression / Pattern",
			Type:       "string",
			Summary:    "Query or pattern expression (JSONPath `$.data.id`, header name, RE2 regex, CSS selector, or boundary spec).",
			WhatItDoes: "Must stay under HTTP extractor size bounds; supports clear capture groups in regex.",
			Example:    `"expression": "$.session.token"`,
		},
		{
			Scope:        "extractor",
			Key:          "on_miss",
			Label:        "On Extractor Miss Policy",
			Type:         "enum",
			Summary:      "Behavior when the extractor finds zero matches (`ignore`, `fail`, `empty`, or `default`).",
			WhatItDoes:   "Governs whether missing matches silently leave `{{var.*}}` untouched or immediately flag correlation breakage.",
			Implications: "Set `fail` on mandatory correlation tokens so the producing step fails instead of sending stale or literal `{{var.*}}` tokens downstream.",
			OptionNotes: map[string]string{
				"":        "Same as `ignore`: leaves any previous value unchanged and passes the step.",
				"ignore":  "Skips variable assignment without failing the step.",
				"empty":   "Assigns empty string `\"\"` to `{{var.<name>}}` on miss.",
				"default": "Assigns `default_value` (HTTP-family protocols only; `default_value` is required).",
				"fail":    "Marks the enclosing HTTP/protocol action failed immediately on miss.",
			},
		},
		{
			Scope:        "extractor",
			Key:          "default_value",
			Label:        "Default Fallback Value",
			Type:         "string",
			Summary:      "Value assigned to `{{var.<name>}}` when `on_miss` is `\"default\"` (HTTP-family only).",
			WhatItDoes:   "Distinguishes an explicit fallback (even `\"\"`) from leaving a variable unset.",
			Implications: "Validation rejects `default_value` if `on_miss` is anything other than `\"default\"`.",
		},
		{
			Scope:      "extractor",
			Key:        "mode",
			Label:      "Match Cardinality Mode",
			Type:       "enum",
			Summary:    "Single match (`\"\"`) vs capture-all array (`\"all\"`, HTTP-family only).",
			WhatItDoes: "Controls whether only the first match is saved or every match populates `<name>_1..N` and `<name>_count`.",
			OptionNotes: map[string]string{
				"":    "Saves the first match directly into `{{var.<name>}}`.",
				"all": "Saves all matches as `{{var.<name>_1}}`..`{{var.<name>_N}}` plus `{{var.<name>_count}}` (HTTP-family only).",
			},
		},
		{
			Scope:      "extractor",
			Key:        "save_offset",
			Label:      "Substring Byte Offset",
			Type:       "int",
			Summary:    "Number of leading bytes skipped from each matched value before saving (>= 0).",
			WhatItDoes: "Reproduces LoadRunner `SaveOffset` slicing safely, clamped to string bounds.",
		},
		{
			Scope:      "extractor",
			Key:        "save_length",
			Label:      "Substring Byte Length",
			Type:       "int",
			Summary:    "Maximum bytes retained after `save_offset` (0 retains the full remainder).",
			WhatItDoes: "Reproduces LoadRunner `SaveLen` truncation.",
		},
		{
			Scope:      "extractor",
			Key:        "convert",
			Label:      "Post-Match Value Transform",
			Type:       "enum",
			Summary:    "Optional encoding conversion applied after extraction (`url_encode`, `url_decode`, `html_decode`, `html_url_encode`).",
			WhatItDoes: "Normalizes HTML entities or percent-encoding before reusing tokens in later requests.",
			OptionNotes: map[string]string{
				"":                "Saves matched characters verbatim.",
				"url_encode":      "Percent-encodes the match for safe reuse inside URLs or form bodies.",
				"url_decode":      "Decodes `%XX` percent-encoding from captured query/location strings.",
				"html_decode":     "Decodes HTML character entities (such as `&amp;` -> `&`) captured from HTML.",
				"html_url_encode": "Decodes HTML entities first and then percent-encodes for URL reuse (VuGen `Convert=HTML_TO_URL`).",
			},
		},
		{
			Scope:        "extractor",
			Key:          "scope",
			Label:        "Extractor Response Scope Filter",
			Type:         "object",
			Summary:      "Expands or filters which sub-responses of an HTTP step are searched (`redirects`, `resources`, `request_url`, `content_type`, `header_names`).",
			WhatItDoes:   "By default only the final HTTP response is inspected; `scope` lets extractors match across redirect hops or downloaded resources cleanly.",
			Implications: "Supported only on HTTP-family protocols.",
		},
		{
			Scope:        "extractor",
			Key:          "dfes",
			Label:        "Pre-Extraction Data Format Chain",
			Type:         "array",
			Summary:      "Ordered decode/transform chain run on the HTTP response body before `expression` executes (`base64`, `gzip`, `json_to_xml`, `xml_to_json`, `url_decode`, etc.).",
			WhatItDoes:   "Decodes wrapped JSON/Base64/URL payloads in memory so clean JSONPath/XPath/regex rules can extract inner fields.",
			Implications: "HTTP-family protocols only; skipped if `source` does not read the body.",
		},

		// --- extractor_scope ---
		{Scope: "extractor_scope", Key: "redirects", Label: "Include Redirect Hops", Type: "enum", Summary: "Whether intermediate 3xx redirect hop statuses and headers are searched (`\"include\"` vs `\"exclude\"`).", WhatItDoes: "Enables extracting tokens or `Set-Cookie`/`Location` values set on redirect responses before reaching the final destination.", OptionNotes: map[string]string{"include": "Searches status and headers on each intermediate redirect hop before checking the final response.", "exclude": "Skips intermediate redirect responses (default)."}},
		{Scope: "extractor_scope", Key: "resources", Label: "Include Embedded Resources", Type: "enum", Summary: "Whether embedded page resources fetched by `download_resources` are also searched (`\"include\"` vs `\"exclude\"`).", WhatItDoes: "Matches LoadRunner sub-resource response correlation semantics.", OptionNotes: map[string]string{"include": "Searches downloaded embedded script/CSS/document responses in arrival order.", "exclude": "Searches only the main document response (default)."}},
		{Scope: "extractor_scope", Key: "request_url", Label: "Filter by Request URL Glob", Type: "string", Summary: "Case-insensitive URL glob (`*`, `?`) filtering which responses in scope are searched.", WhatItDoes: "Avoids matching false-positive tokens across unrelated redirect or resource hosts."},
		{Scope: "extractor_scope", Key: "content_type", Label: "Filter by Content-Type Glob", Type: "string", Summary: "Glob matching `Content-Type` header (`text/html*`, `*json*`) before running the extractor.", WhatItDoes: "Prevents HTML/CSS extractors from scanning binary images or mismatching types."},
		{Scope: "extractor_scope", Key: "header_names", Label: "Restrict Header Names", Type: "array", Summary: "Limits `header`, `all`, or `cookies` searches strictly to named response headers (max 64).", WhatItDoes: "Speeds header scans and prevents accidental matches on unrelated headers."},

		// --- assertion ---
		{
			Scope:        "assertion",
			Key:          "type",
			Label:        "Assertion Rule Type",
			Type:         "enum",
			Summary:      "Validation check evaluated against the response status, timing, headers, or body.",
			WhatItDoes:   "Controls pass/fail criteria for the step using exact HTTP, SOAP, WebSocket, or browser checks.",
			Implications: "Always include content assertions (`text_contains`, `body_contains`, `header_contains`, `aura_actions_success`) on critical business steps rather than relying on HTTP status alone.",
			OptionNotes: map[string]string{
				"status_code":               "Requires integer HTTP status equal to `expected` (supports `{{...}}`).",
				"status_code_not":           "Requires integer HTTP status NOT equal to `expected`.",
				"status_code_range":         "Requires HTTP status within inclusive `[min, max]` bounds.",
				"response_time_ms":          "Fails if step duration exceeds `max` milliseconds.",
				"body_contains":             "Requires response body to contain substring `value` (honors `case_insensitive`).",
				"body_not_contains":         "Requires response body NOT to contain substring `value`.",
				"text_contains":             "Requires literal/RE2 `value` in `source` (`body`, `headers`, or `all`).",
				"text_not_contains":         "Requires literal/RE2 `value` NOT to appear in `source`.",
				"text_matches":              "Requires RE2 regex pattern `value` to match inside `source`.",
				"text_not_matches":          "Requires RE2 regex pattern `value` NOT to match inside `source`.",
				"header_contains":           "Checks that response header `value` exists and contains `expected`.",
				"body_regex_capture_equals": "Runs RE2 pattern `value` on body and requires capture group 1 (or full match) to equal `expected`.",
				"aura_actions_success":      "Structurally verifies Salesforce Aura sub-action envelopes (`config.http.aura_recorded_failures` applies).",
			},
		},
		{Scope: "assertion", Key: "expected", Label: "Expected Value", Type: "any", Summary: "Expected target value (integer status code, header substring, regex capture equality string, or Aura recorded baseline).", WhatItDoes: "Supports `{{...}}` templates evaluated dynamically per VUser before comparison."},
		{Scope: "assertion", Key: "value", Label: "Pattern / Text / Header Name", Type: "string", Summary: "Substring, RE2 pattern, or HTTP header name checked by text, body, regex, or header assertions.", WhatItDoes: "Supports `{{...}}` template substitution matched literally inside text assertions."},
		{Scope: "assertion", Key: "min", Label: "Minimum Bound", Type: "int", Summary: "Inclusive lower bound for `status_code_range` assertions.", WhatItDoes: "Must be <= `max` when both are non-zero."},
		{Scope: "assertion", Key: "max", Label: "Maximum Bound", Type: "int", Summary: "Inclusive upper status bound (`status_code_range`) or latency SLA ceiling in ms (`response_time_ms`).", WhatItDoes: "Marks the step failed if response time exceeds `max` ms."},
		{Scope: "assertion", Key: "case_insensitive", Label: "Case-Insensitive Match", Type: "boolean", Summary: "Ignores ASCII letter casing in `body_contains`, `body_not_contains`, and `text_*` assertions.", WhatItDoes: "Matches LoadRunner's `Text/IC` check modifier cleanly."},
		{Scope: "assertion", Key: "source", Label: "Assertion Search Surface", Type: "enum", Summary: "Response surface scanned by `text_*` assertions (`body`, `headers`, or `all`).", WhatItDoes: "Validates headers or raw response blocks without custom regex workarounds.", OptionNotes: map[string]string{
			"body":    "Searches the decoded response body only (default).",
			"headers": "Searches the formatted raw response header lines (`Name: value`).",
			"all":     "Searches response headers, blank separator, then response body.",
		}},
		{Scope: "assertion", Key: "legacy_html_check", Label: "Legacy HTML Check Flag", Type: "boolean", Summary: "Identifies imported VuGen `web_find` checks gated by `config.http.legacy_html_checks`.", WhatItDoes: "Allows disabling legacy imported checks uniformly via config without deleting step assertions."},
	}

	combined := make([]DSLKeywordHelp, 0, len(core)+len(parameterDSLKeywordHelp))
	combined = append(combined, core...)
	combined = append(combined, parameterDSLKeywordHelp...)
	return combined
}()

var canonicalDSLTemplates = []DSLTemplateHelp{
	{
		Key:          "param",
		Syntax:       "{{param.<name>}}",
		Category:     "namespace",
		Summary:      "Reads the current value of a typed parameter declared in `script.parameters`.",
		WhatItDoes:   "Evaluates according to the parameter's configured refresh cadence (`once`, `each_iteration`, `each_occurrence`), uniqueness, and exhaustion rule.",
		Implications: "Use `{{param.*}}` whenever you need block allocation, `same_line_as` multi-column sync, formatted dates, or deterministic sequences.",
		Example:      `"target": "/api/users/{{param.user_id}}"`,
	},
	{
		Key:          "var",
		Syntax:       "{{var.<name>}}",
		Category:     "namespace",
		Summary:      "Reads a per-VUser variable populated by an action `extractor` or `for_each` loop.",
		WhatItDoes:   "Resolves runtime correlation values (tokens, session IDs, order IDs, `<name>_1..N` multi-match results, or `<for_each.var>.<col>`) dynamically.",
		Implications: "If the producing extractor missed and used `on_miss: \"ignore\"`, the literal placeholder or stale prior-iteration value may persist — prefer `on_miss: \"fail\"` on critical IDs.",
		Example:      `"headers": {"Authorization": "Bearer {{var.access_token}}"}`,
	},
	{
		Key:          "data",
		Syntax:       "{{data.<source>.<column>}}",
		Category:     "namespace",
		Summary:      "Reads a column directly from a declared entry in `script.data_sources`.",
		WhatItDoes:   "Draws rows using the data source's configured `strategy` (`sequential`, `random`, `unique`, or `pop`).",
		Implications: "For cross-column synchronization (`same_line_as`) or `each_occurrence` refresh control, define a `file` parameter backed by that data source instead.",
		Example:      `"body": "{\"email\":\"{{data.users.email}}\"}"`,
	},
	{
		Key:          "file",
		Syntax:       "{{file.<source>}}",
		Category:     "namespace",
		Summary:      "Resolves a governed file asset declared in `script.data_sources` (`type: \"file\"`).",
		WhatItDoes:   "Substitutes the file's content in template-expanded fields such as `body` and `body_multipart` part values (the usual file-upload part value).",
		Implications: "Distributed runs stage referenced files automatically across all generator pods. `body_file` does not resolve `{{file.*}}`; it is a local path read when a script loads from disk.",
		Example:      `"body_multipart": {"parts": [{"name": "invoice", "filename": "invoice.pdf", "value": "{{file.invoice_pdf}}"}]}`,
	},
	{
		Key:          "secret",
		Syntax:       "{{secret.<name>}}",
		Category:     "namespace",
		Summary:      "Resolves an encrypted project secret from the configured secret store at execution time.",
		WhatItDoes:   "Injects API keys, passwords, client secrets, and connection strings dynamically while shielding plaintext credentials out of script JSON, Git, and redacted run logs.",
		Implications: "The secret must exist in the owning `project_id`; client-side debug UIs never disclose secret values.",
		Example:      `"password": "{{secret.service_account_pw}}"`,
	},
	{
		Key:          "env",
		Syntax:       "{{env.<KEY>}}",
		Category:     "namespace",
		Summary:      "Reads an operator-permitted execution environment variable (`APEXLOAD_*` / run environment binding).",
		WhatItDoes:   "Allows injecting deployment coordinates across environments without modifying script JSON.",
		Implications: "Sensitive host environment variables are blocked by environment resolution policies.",
		Example:      `"base_url": "{{env.TARGET_BASE_URL}}"`,
	},
	{
		Key:          "run.id",
		Syntax:       "{{run.id}}",
		Category:     "namespace",
		Summary:      "Expands to the controller-managed test run ID for this execution.",
		WhatItDoes:   "Unique per managed run (useful for idempotency keys, correlation trace headers, or cleaning up test records tagged by run ID).",
		Implications: "Disallowed in non-runtime schema/secret key fields; inspect `ValidateScriptIssues` if placed in unsupported control paths.",
		Example:      `"headers": {"X-Perf-Run": "{{run.id}}"}`,
	},
	{
		Key:          "fn.uuid",
		Syntax:       "{{fn.uuid()}}",
		Category:     "function",
		Summary:      "Generates a fresh RFC 4122 random UUID v4 string on every evaluation.",
		WhatItDoes:   "Produces a unique lowercase UUID (aliases `{{fn.uuid}}` and `{{fn.uuid.v4}}`) for request IDs, idempotency headers, or unique payloads.",
		Implications: "Evaluates freshly each time a step runs; create a `uuid` parameter in `script.parameters` if you need one UUID pinned across an iteration (`update: \"each_iteration\"`).",
		Example:      `"headers": {"X-Request-Id": "{{fn.uuid()}}"}`,
	},
	{
		Key:        "fake.uuid",
		Syntax:     "{{fake.uuid}}",
		Category:   "function",
		Summary:    "Compatibility alias for `{{fn.uuid()}}` generating a random UUID v4 string.",
		WhatItDoes: "Produces a unique random UUID every time the template expression is evaluated.",
		Example:    `"value": "{{fake.uuid}}"`,
	},
	{
		Key:          "fake.email",
		Syntax:       "{{fake.email}}",
		Category:     "function",
		Summary:      "Generates a synthetic `<12 lowercase letters/digits>@example.test` email address per evaluation.",
		WhatItDoes:   "Synthesizes disposable valid-looking test addresses in the reserved `example.test` domain.",
		Implications: "Use `{{fake.email}}` rather than real customer domains so test notifications never leave sandbox sinks. A target that validates the domain must accept `example.test`.",
		Example:      `"body": "{\"email\":\"{{fake.email}}\"}"`,
	},
	{
		Key:          "fn.timestamp.unix",
		Syntax:       "{{fn.timestamp.unix()}}",
		Category:     "function",
		Summary:      "Current timestamp in Unix epoch seconds.",
		WhatItDoes:   "Evaluates to integer seconds since `1970-01-01T00:00:00Z` at step execution time.",
		Implications: "Use a `timestamp` parameter in `script.parameters` if you need custom offsets (`offset_seconds`) or iteration caching.",
		Example:      `"target": "/api/events?ts={{fn.timestamp.unix()}}"`,
	},
	{
		Key:        "fn.timestamp.unix_ms",
		Syntax:     "{{fn.timestamp.unix_ms()}}",
		Category:   "function",
		Summary:    "Current timestamp in Unix epoch milliseconds.",
		WhatItDoes: "Evaluates to integer milliseconds since epoch (`fn.timestamp.unix_ms()` / `fn.timestamp.unix_ms`).",
		Example:    `"body": "{\"sent_at_ms\":{{fn.timestamp.unix_ms()}}}"`,
	},
	{
		Key:          "fn.timestamp.iso8601",
		Syntax:       "{{fn.timestamp.iso8601()}}",
		Category:     "function",
		Summary:      "Current generator-local time formatted as an ISO 8601 (RFC 3339) string.",
		WhatItDoes:   "Formats the current time in the generator's local time zone as `YYYY-MM-DDTHH:MM:SS±hh:mm` (`Z` only when that zone is UTC) per step evaluation.",
		Implications: "Use a `date_time` or `timestamp` parameter in `script.parameters` when you need custom timezone, layout, or iteration-scoped caching.",
		Example:      `"body": "{\"created_at\":\"{{fn.timestamp.iso8601()}}\"}"`,
	},
	{
		Key:          "fn.timestamp.rfc3339",
		Syntax:       "{{fn.timestamp.rfc3339()}}",
		Category:     "function",
		Summary:      "Current generator-local time formatted per RFC 3339.",
		WhatItDoes:   "Emits the current time in the generator's local time zone in RFC 3339 (`YYYY-MM-DDTHH:MM:SS±hh:mm`, `Z` only when that zone is UTC) notation at evaluation time; same output as `fn.timestamp.iso8601`.",
		Implications: "Use a `timestamp` parameter with `format: \"rfc3339_nano\"` if sub-second precision is required.",
		Example:      `"headers": {"X-Timestamp": "{{fn.timestamp.rfc3339()}}"}`,
	},
	{
		Key:          "fn.random",
		Syntax:       "{{fn.random(min,max)}}",
		Category:     "function",
		Summary:      "Generates a random integer uniformly between `min` and `max`, inclusive.",
		WhatItDoes:   "Samples a fresh integer `[min, max]` per template evaluation. `min` must not exceed `max`; reversed bounds leave the template unresolved.",
		Implications: "For seeded deterministic repeats or zero-padding (`pad_width`), declare a `random_number` parameter in `script.parameters`.",
		Example:      `"target": "/api/items/{{fn.random(1,500)}}"`,
	},
	{
		Key:          "fn.random_string",
		Syntax:       "{{fn.random_string(n)}}",
		Category:     "function",
		Summary:      "Generates a random alphanumeric string of length `n` (required, a positive integer).",
		WhatItDoes:   "Produces a random alphanumeric token on every evaluation for uniqueness or fuzzing payloads. `{{fn.random_string}}` or `{{fn.random_string()}}` without a length stays unresolved.",
		Implications: "For custom character sets (`charset`) or seeded repeatability, declare a `random_string` parameter instead.",
		Example:      `"body": "{\"nonce\":\"{{fn.random_string(16)}}\"}"`,
	},
}

var (
	dslKeywordByScopeKey = func() map[string]DSLKeywordHelp {
		m := make(map[string]DSLKeywordHelp, len(canonicalDSLKeywords))
		for _, item := range canonicalDSLKeywords {
			m[item.Scope+"."+item.Key] = item
		}
		return m
	}()
	dslKeywordLookupOrder = []string{
		"script",
		"action",
		"extractor",
		"extractor_scope",
		"assertion",
		"control",
		"parameter",
		"data_source",
		"config_section",
	}
	dslTemplateByKey = func() map[string]DSLTemplateHelp {
		m := make(map[string]DSLTemplateHelp, len(canonicalDSLTemplates))
		for _, item := range canonicalDSLTemplates {
			m[item.Key] = item
		}
		return m
	}()
)

func cloneDSLKeywordHelp(in DSLKeywordHelp) DSLKeywordHelp {
	out := in
	if in.OptionNotes != nil {
		out.OptionNotes = maps.Clone(in.OptionNotes)
	}
	return out
}

// HelpCatalog returns a deep copy of the authoritative rich contextual help
// catalog covering ScriptConfig paths, DSL keywords across all structural
// scopes, and template namespaces/functions.
func HelpCatalog() HelpCatalogDoc {
	keywords := make([]DSLKeywordHelp, len(canonicalDSLKeywords))
	for i, kw := range canonicalDSLKeywords {
		keywords[i] = cloneDSLKeywordHelp(kw)
	}
	return HelpCatalogDoc{
		ConfigFields: ConfigRichHelp(),
		Keywords:     keywords,
		Templates:    slices.Clone(canonicalDSLTemplates),
	}
}

// LookupDSLKeywordHelp looks up contextual help for a DSL keyword by scope
// and key. When scope is empty, dotted "<scope>.<key>" inputs are resolved
// first, followed by a deterministic search across structural scopes.
func LookupDSLKeywordHelp(scope string, key string) (DSLKeywordHelp, bool) {
	normKey := strings.ToLower(strings.TrimSpace(key))
	if normKey == "" {
		return DSLKeywordHelp{}, false
	}
	normScope := strings.ToLower(strings.TrimSpace(scope))
	if normScope != "" {
		if entry, ok := dslKeywordByScopeKey[normScope+"."+normKey]; ok {
			return cloneDSLKeywordHelp(entry), true
		}
		return DSLKeywordHelp{}, false
	}
	if dot := strings.IndexByte(normKey, '.'); dot > 0 && dot < len(normKey)-1 {
		scoped := normKey[:dot]
		if scoped == "config" {
			scoped = "config_section"
		}
		bare := normKey[dot+1:]
		if entry, ok := dslKeywordByScopeKey[scoped+"."+bare]; ok {
			return cloneDSLKeywordHelp(entry), true
		}
	}
	for _, candidateScope := range dslKeywordLookupOrder {
		if entry, ok := dslKeywordByScopeKey[candidateScope+"."+normKey]; ok {
			return cloneDSLKeywordHelp(entry), true
		}
	}
	return DSLKeywordHelp{}, false
}

// LookupDSLTemplateHelp resolves a `{{...}}` expression (or bare template token
// like `param.user_id` or `fn.random(1,10)`) to canonical template documentation.
// Concrete user identifier names are never echoed back in the returned struct.
func LookupDSLTemplateHelp(expr string) (DSLTemplateHelp, bool) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return DSLTemplateHelp{}, false
	}
	if strings.HasPrefix(trimmed, "{{") {
		trimmed = strings.TrimPrefix(trimmed, "{{")
		trimmed = strings.TrimSuffix(trimmed, "}}")
		trimmed = strings.TrimSpace(trimmed)
	}
	if trimmed == "" {
		return DSLTemplateHelp{}, false
	}
	if paren := strings.IndexByte(trimmed, '('); paren >= 0 {
		trimmed = strings.TrimSpace(trimmed[:paren])
	}
	lower := strings.ToLower(trimmed)

	// Normalize exact aliases before namespace prefix matching.
	if lower == "fn.uuid.v4" {
		lower = "fn.uuid"
	}
	if entry, ok := dslTemplateByKey[lower]; ok {
		return entry, true
	}

	switch {
	case strings.HasPrefix(lower, "param."):
		return dslTemplateByKey["param"], true
	case strings.HasPrefix(lower, "var."):
		return dslTemplateByKey["var"], true
	case strings.HasPrefix(lower, "secret."):
		return dslTemplateByKey["secret"], true
	case strings.HasPrefix(lower, "env."):
		return dslTemplateByKey["env"], true
	case strings.HasPrefix(lower, "data."):
		return dslTemplateByKey["data"], true
	case strings.HasPrefix(lower, "file."):
		return dslTemplateByKey["file"], true
	}
	return DSLTemplateHelp{}, false
}
