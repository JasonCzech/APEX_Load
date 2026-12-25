package dsl

// extendedConfigRichHelpEntries provides authored contextual help for the core,
// transport, security, timing, run-logic, and diagnostic config catalog paths.
var extendedConfigRichHelpEntries = []ConfigFieldRichHelp{
	// --- target_identity ---
	{
		Path:         "config.native_services.live_tables",
		WhatItDoes:   "Declares the named Live Tables (`{{table}}`) and operations (`pop`, `push`, `update`, etc.) required when this script executes.",
		Implications: "Allows pre-run validation and dashboard planning to verify bound queue/table aliases before dispatching VUsers across distributed generators.",
	},
	{
		Path:         "config.sampler_schedules",
		WhatItDoes:   "Defines shared rate-shaping schedules referenced by individual action pacing IDs.",
		Implications: "Use when specific endpoints or polling actions must follow an independent rate schedule inside an iteration without slowing the rest of the VUser flow.",
	},
	{
		Path:         "config.jmeter.profile",
		WhatItDoes:   "Records the source-engine compatibility profile preserved when importing a JMeter test plan.",
		Implications: "Metadata for import provenance and parity auditing; editing protocol-native APEX Load fields supersedes JMeter compatibility defaults.",
	},
	{
		Path:         "config.jmeter.source_plan_id",
		WhatItDoes:   "Identifies the originating JMeter `.jmx` Test Plan node from which this script was converted.",
		Implications: "Used for source traceability and re-import mapping; does not change runtime traffic generation.",
	},
	{
		Path:         "config.jmeter.source_group_id",
		WhatItDoes:   "Identifies the specific JMeter Thread Group element that produced this APEX Load script.",
		Implications: "Helps operators correlate imported scenarios back to multi-thread-group JMeter test plans during validation.",
	},
	{
		Path:         "config.jmeter.timezone",
		WhatItDoes:   "IANA timezone identifier preserved for imported JMeter `__time` and date formatting functions.",
		Implications: "Ensures time-stamped payloads behave consistently with the original JMeter environment regardless of generator pod TZ.",
	},
	{
		Path:         "config.jmeter.context_confirmed",
		WhatItDoes:   "Marks that an operator has reviewed and confirmed the imported JMeter execution and messaging context.",
		Implications: "Imported plans requiring operator confirmation should be verified in Shakeout before running at production VUser scale.",
	},
	{
		Path:         "config.jmeter.configuration_id",
		WhatItDoes:   "Associates this script with a named broker or client configuration element extracted from the source JMeter plan.",
		Implications: "Audit identifier linking generated config back to its original JMeter Config Element.",
	},
	{
		Path:         "config.jmeter.producer_lifecycle",
		WhatItDoes:   "Captures the JMS/Kafka messaging producer reuse model imported from JMeter.",
		Implications: "Creating producers per action inflates connection churn and broker handshake overhead compared with per-thread or shared lifecycles.",
		OptionNotes: map[string]string{
			"per_thread":    "Reuses one producer instance per VUser thread across iterations.",
			"per_iteration": "Creates and closes the producer on every iteration boundary.",
			"per_action":    "Creates a fresh producer for every messaging step (highest handshake overhead).",
			"shared":        "Shares a pooled producer instance across multiple virtual users.",
		},
	},
	{
		Path:         "config.jmeter.sample_timing",
		WhatItDoes:   "Defines which acknowledgement boundary marks the end of a measured messaging sampler.",
		Implications: "Switch carefully between `send_only` and `round_trip` when comparing legacy JMeter latency baselines.",
		OptionNotes: map[string]string{
			"send_only":  "Stops the timer as soon as the outbound message leaves the client buffer.",
			"broker_ack": "Measures through broker acknowledgement of message persistence or enqueue.",
			"round_trip": "Measures full request-reply latency including waiting for the correlated response.",
		},
	},
	{
		Path:         "config.websocket.origin",
		WhatItDoes:   "Sets the HTTP `Origin` header sent during the WebSocket `Upgrade` handshake.",
		Implications: "Required by WebSocket gateways and CSRF-protected servers that enforce allowed WebSocket origins; leave unset if the server does not check `Origin`.",
	},
	{
		Path:         "config.grpc.authority",
		WhatItDoes:   "Overrides the HTTP/2 `:authority` pseudo-header transmitted on outbound gRPC calls.",
		Implications: "Useful when routing through IP addresses, port-forwards, or multi-tenant proxies where TLS SNI or `:authority` virtual routing must match the upstream service name.",
	},
	{
		Path:         "config.database.driver",
		WhatItDoes:   "Selects the compiled SQL driver backend used for database actions.",
		Implications: "Only PostgreSQL (`postgres`) and SQLite (`sqlite`/`sqlite3`) execute natively; legacy `mysql`, `oracle`, or `odbc` values from imports load for review but fail validation before running.",
		OptionNotes: map[string]string{
			"postgres": "Uses the native Go `pgx` PostgreSQL driver with parameterized bindings and connection pooling.",
			"sqlite":   "Executes against an in-memory SQLite database only: the DSN must be `:memory:` or a `file:...mode=memory` URI; database file paths are refused.",
			"sqlite3":  "Compatibility alias for `sqlite`.",
		},
	},
	{
		Path:         "config.network.subprotocol",
		WhatItDoes:   "Selects the low-level transport or application protocol executed by `network_*` steps.",
		Implications: "Must match the `config.network.address` / `port` endpoint and action family authored in the script.",
		OptionNotes: map[string]string{
			"dns":     "DNS lookup queries over UDP/TCP.",
			"tcp":     "Raw TCP socket connect, send, and receive.",
			"udp":     "Connectionless UDP datagram send/receive.",
			"winsock": "LoadRunner Winsock-imported raw socket scripts.",
			"ftp":     "FTP/FTPS file transfer commands.",
			"smtp":    "SMTP/SMTPS mail submission (`from`, `to` defaults apply).",
			"pop3":    "POP3/POP3S mailbox retrieval.",
			"imap":    "IMAP/IMAPS mailbox inspection.",
			"ldap":    "LDAP/LDAPS directory bind and search (`base_dn` applies).",
		},
	},
	{
		Path:         "config.network.host",
		WhatItDoes:   "Default target hostname or IP address for network protocol operations.",
		Implications: "Pairs with `config.network.port` when a combined `config.network.address` is not provided.",
	},
	{
		Path:         "config.network.port",
		WhatItDoes:   "Default TCP or UDP port number for network protocol connections.",
		Implications: "Action-level host/port settings override this script default when specified.",
	},
	{
		Path:         "config.network.address",
		WhatItDoes:   "Combined `host:port` target endpoint for network protocol sockets.",
		Implications: "Takes precedence over or complements separate `host` and `port` fields depending on action parameters; supports IPv6 bracket notation (`[::1]:port`).",
	},
	{
		Path:         "config.appium.server_url",
		WhatItDoes:   "URL of the Appium WebDriver server controlling the observer's real devices or simulators.",
		Implications: "Appium observes one device, or each device of `config.appium.devices`, alongside load generators; ensure the URL is reachable from the controller or designated runner.",
	},
	{
		Path:         "config.browser.device_profile",
		WhatItDoes:   "Applies a curated Playwright device preset (viewport dimensions, pixel ratio, touch capabilities, and user agent).",
		Implications: "Preset values act as defaults that explicit `viewport`, `user_agent`, or `touch_mode` fields can selectively override.",
		OptionNotes: map[string]string{
			"":              "Uses custom viewport dimensions or desktop 1440x900 defaults.",
			"desktop_1080p": "Standard 1920x1080 desktop Chromium profile with mouse pointer semantics.",
			"galaxy_s24":    "Android mobile profile for Samsung Galaxy S24 with touch enabled.",
			"ipad_air":      "Tablet profile for iPad Air with touch enabled.",
			"iphone_15_pro": "High-DPI iOS mobile profile for iPhone 15 Pro.",
			"iphone_se":     "Compact iOS mobile profile testing responsive narrow layouts.",
			"pixel_8":       "Android Pixel 8 mobile profile with touch enabled.",
		},
	},
	{
		Path:         "config.browser.orientation",
		WhatItDoes:   "Selects portrait or landscape orientation when using a responsive or mobile `device_profile`.",
		Implications: "Swapping orientation exchanges effective viewport width and height, affecting responsive breakpoints and element visibility.",
		OptionNotes: map[string]string{
			"":          "Keeps the chosen device profile's native default orientation.",
			"portrait":  "Orients the viewport vertically (height >= width).",
			"landscape": "Orients the viewport horizontally (width >= height).",
		},
	},
	{
		Path:         "config.browser.user_agent",
		WhatItDoes:   "Explicit `User-Agent` string configured on the Chromium browser context.",
		Implications: "Overrides the device profile default; avoid setting mismatched UA headers when targeting bot-sensitive or browser-version-gated portals.",
	},
	{
		Path:         "config.browser.locale",
		WhatItDoes:   "BCP 47 locale tag (such as `en-US` or `fr-FR`) injected into `navigator.language` and formatting APIs.",
		Implications: "Controls `Accept-Language` and `Intl` date/number formatting during real-browser execution.",
	},
	{
		Path:         "config.browser.system_language",
		WhatItDoes:   "Explicit language value exposed to page scripts via `navigator.language`.",
		Implications: "Use alongside `config.browser.locale` when web applications gate copy or localization bundles on JS navigator properties.",
	},
	{
		Path:         "config.browser.timezone",
		WhatItDoes:   "IANA timezone identifier (for example `America/New_York` or `UTC`) emulated inside the browser context.",
		Implications: "Prevents generator host timezone differences from breaking date-pickers or timezone-sensitive assertions.",
	},
	{
		Path:         "config.browser.touch_mode",
		WhatItDoes:   "Forces `hasTouch` support on or off in the browser context.",
		Implications: "Leave unset to inherit from `config.browser.device_profile`; enabling on desktop sizes may alter hover menus to touch handlers.",
	},
	{
		Path:         "config.browser.available_screen_width",
		WhatItDoes:   "Sets emulated `window.screen.availWidth` in CSS pixels.",
		Implications: "0 leaves screen width derived automatically from viewport or device profile.",
	},
	{
		Path:         "config.browser.available_screen_height",
		WhatItDoes:   "Sets emulated `window.screen.availHeight` in CSS pixels.",
		Implications: "0 leaves screen height derived automatically from viewport or device profile.",
	},
	{
		Path:         "config.browser.viewport.width",
		WhatItDoes:   "Browser viewport width in CSS pixels (default 1440 when unset and no device profile overrides it).",
		Implications: "Ensure sufficient width so navigation menus and action buttons referenced by CSS/text selectors are visible without unexpected responsive collapse.",
	},
	{
		Path:         "config.browser.viewport.height",
		WhatItDoes:   "Browser viewport height in CSS pixels (default 900).",
		Implications: "Affects above-the-fold layout checks and LCP target visibility for client metrics.",
	},
	{
		Path:         "config.browser.geolocation.latitude",
		WhatItDoes:   "Latitude in decimal degrees supplied when the page requests browser geolocation.",
		Implications: "Requires `longitude` as well to form a valid emulated coordinate.",
	},
	{
		Path:         "config.browser.geolocation.longitude",
		WhatItDoes:   "Longitude in decimal degrees supplied when the page requests browser geolocation.",
		Implications: "Requires `latitude` as well to form a valid emulated coordinate.",
	},
	{
		Path:         "config.browser.geolocation.accuracy",
		WhatItDoes:   "Reported positional accuracy radius in meters for emulated geolocation.",
		Implications: "Defaults to exact precision when omitted; raise only if testing coarse location UX.",
	},
	{
		Path:         "config.sapgui.connection_string",
		WhatItDoes:   "SAP GUI router string or application server connection specification.",
		Implications: "Note that `sap_gui` actions are authorable and importable for coverage review, but no runtime `sap_gui` protocol executor is bundled yet.",
	},
	{
		Path:         "config.sapgui.client",
		WhatItDoes:   "Three-digit SAP client/mandant number (for example `100`).",
		Implications: "Preserved from LoadRunner SAP GUI imports for target environment identification.",
	},
	{
		Path:         "config.sapgui.language",
		WhatItDoes:   "Two-letter SAP logon language code (default `EN`).",
		Implications: "Determines localized screen labels and status bar messages during SAP GUI imports.",
	},
	{
		Path:         "config.jms.provider",
		WhatItDoes:   "Identifies the target JMS broker family (`solace`, `servicebus`, or `ibmmq`).",
		Implications: "Fixed automatically by the script protocol (`jms-solace`, `jms-servicebus`, `jms-ibmmq`); scenario overrides may restate only the matching provider.",
		OptionNotes: map[string]string{
			"solace":     "Solace PubSub+ broker (supports AMQP built-in or optional sidecar adapter).",
			"servicebus": "Azure Service Bus queue/topic messaging.",
			"ibmmq":      "IBM MQ queue/topic messaging.",
		},
	},
	{
		Path:         "config.jms.broker_url",
		WhatItDoes:   "JMS broker connection URI or endpoint host:port.",
		Implications: "Include the scheme expected by the provider (such as `amqps://...`); ignored when `config.jms.mock` is true.",
	},
	{
		Path:         "config.jms.message_vpn",
		WhatItDoes:   "Solace PubSub+ Message VPN name passed only to the optional Solace sidecar adapter (`properties.adapter=sidecar`).",
		Implications: "The built-in AMQP adapter derives the Solace VPN from port or TLS SNI and ignores this field.",
	},
	{
		Path:         "config.jms.client_id",
		WhatItDoes:   "Client identifier registered on the JMS connection for durable topic subscriptions.",
		Implications: "Avoid setting a static `client_id` across many concurrent VUsers if the broker enforces unique active client IDs per connection.",
	},
	{
		Path:         "config.jms.destination",
		WhatItDoes:   "Default queue or topic name used when a JMS produce/consume action omits an explicit destination.",
		Implications: "Reduces duplication across actions and simplifies targeting staging vs production queues via runtime overrides.",
	},
	{
		Path:         "config.kafka.brokers",
		WhatItDoes:   "List of `host:port` Kafka bootstrap broker endpoints.",
		Implications: "Ignored when `config.kafka.mock` is enabled; requires a binary built with `-tags kafka_real` for real network clusters.",
	},
	{
		Path:         "config.kafka.client_id",
		WhatItDoes:   "Logical `client.id` string sent in Kafka protocol requests for broker quota tracking and logs.",
		Implications: "Useful for identifying APEX Load traffic cleanly in broker request logs and client-id quotas.",
	},
	{
		Path:         "config.kafka.topic",
		WhatItDoes:   "Default Kafka topic used by `kafka_produce`, `kafka_consume`, and `kafka_request_reply` when not set on the step.",
		Implications: "Supports templating or scenario overrides to isolate load tests on dedicated perf topics.",
	},
	{
		Path:         "config.kafka.schema_registry_url",
		WhatItDoes:   "Confluent-compatible Schema Registry base URL used when serializing Avro or JSON Schema records.",
		Implications: "Applies when `config.kafka.serialization` is `json_schema` or `avro` unless a fixed `schema_id` is configured.",
	},
	{
		Path:         "config.eventhubs.namespace",
		WhatItDoes:   "Fully qualified Azure Event Hubs namespace host (for example `my-ns.servicebus.windows.net`).",
		Implications: "Required when authenticating with Azure AD (`auth_type: aad`); ignored when using `config.eventhubs.mock`.",
	},
	{
		Path:         "config.eventhubs.event_hub",
		WhatItDoes:   "Default Event Hub entity name targeted by `eventhubs_produce` and `eventhubs_consume` actions.",
		Implications: "Individual actions may override the hub name per step if needed.",
	},

	// --- think_time ---
	{
		Path:         "config.think_time.min_percent",
		WhatItDoes:   "Lower percentage bound (relative to recorded `delay_ms`) when `config.think_time.type` is `random_percentage`.",
		Implications: "For example, `50` means a 2000 ms action delay pauses for at least 1000 ms before scaling by `multiplier`.",
	},
	{
		Path:         "config.think_time.max_percent",
		WhatItDoes:   "Upper percentage bound (relative to recorded `delay_ms`) when `config.think_time.type` is `random_percentage`.",
		Implications: "Must be greater than or equal to `min_percent` to keep uniform random percentage sampling well-defined.",
	},
	{
		Path:         "config.think_time.std_ms",
		WhatItDoes:   "Standard deviation in milliseconds when `config.think_time.distribution` uses normal/Gaussian jitter.",
		Implications: "Higher values increase think-time dispersion; resulting delays stay clamped by `min_ms`, `max_ms`, and `limit_ms`.",
	},
	{
		Path:         "config.think_time.min_ms",
		WhatItDoes:   "Minimum think-time delay floor in milliseconds.",
		Implications: "Prevents zero-delay bursts when random or Gaussian distributions dip too low.",
	},
	{
		Path:         "config.think_time.max_ms",
		WhatItDoes:   "Upper bound in milliseconds for `uniform` draws and the clamp for `gaussian`/`normal` draws; `exponential` draws are clamped at 4 × `max_ms`, not at `max_ms`.",
		Implications: "Note the difference from `limit_ms`: `max_ms` shapes distribution tails before scaling, while `limit_ms` caps the final scaled delay. Set `limit_ms` when a pause must never exceed a value.",
	},
	{
		Path:         "config.think_time.force",
		WhatItDoes:   "Boolean flag that only applies when set on a step's own `think_time` (`think_time.force`).",
		Implications: "On a step's `think_time` it forces that exact pause even when `ignore`, `multiplier`, or `limit_ms` is active (the pause still runs only with `think_time_after: true`); setting it under top-level `config.think_time` has no runtime effect.",
	},

	// --- run_logic_pacing ---
	{
		Path:         "config.run_logic.global_iterations",
		WhatItDoes:   "Sets a shared total iteration budget coordinated across all VUsers in the scenario group.",
		Implications: "Use for finite batch workloads (such as draining exactly 10,000 CSV records across 100 VUsers) rather than fixed-duration soak tests.",
	},
	{
		Path:         "config.run_logic.max_transactions",
		WhatItDoes:   "Stops the group once the aggregate count of completed named business transactions reaches this threshold.",
		Implications: "Allows exact transaction-count termination regardless of per-VUser throughput skew.",
	},
	{
		Path:         "config.run_logic.blocks",
		WhatItDoes:   "Declares named sequential, random, or percentage execution blocks inside the main action flow.",
		Implications: "Used with `config.run_logic.block_scheduling` (`sequential`, `random`, `percentage`) to model realistic multi-branch user mixes in one script.",
	},
	{
		Path:         "config.run_logic.action_sequence",
		WhatItDoes:   "Records the ordered lifecycle sections imported from legacy LoadRunner or JMeter sources.",
		Implications: "Informational provenance for section ordering; does not reorder execution, except on `java_vuser` where any non-empty value disables shared-JVM pooling.",
		OptionNotes: map[string]string{
			"init":       "Native APEX Load initialization section.",
			"action":     "Native APEX Load repeated iteration section.",
			"teardown":   "Native APEX Load cleanup section.",
			"vuser_init": "Imported LoadRunner `vuser_init` block.",
			"vuser_end":  "Imported LoadRunner `vuser_end` block.",
		},
	},
	{
		Path:         "config.pacing.min_delay_ms",
		WhatItDoes:   "Lower bound in milliseconds for uniform random post-iteration delay when `pacing.type` is `random_delay`.",
		Implications: "Sleeps a uniformly sampled delay between `min_delay_ms` and `max_delay_ms` after each iteration finishes.",
	},
	{
		Path:         "config.pacing.max_delay_ms",
		WhatItDoes:   "Upper bound in milliseconds for uniform random post-iteration delay when `pacing.type` is `random_delay`.",
		Implications: "Must be >= `min_delay_ms`; widens inter-iteration randomization to prevent synchronized request spikes.",
	},
	{
		Path:         "config.pacing.min_interval_ms",
		WhatItDoes:   "Lower bound in milliseconds for start-to-start iteration interval when `pacing.type` is `random_interval`.",
		Implications: "Keeps throughput less sensitive to minor backend latency shifts compared with `random_delay`.",
	},
	{
		Path:         "config.pacing.max_interval_ms",
		WhatItDoes:   "Upper bound in milliseconds for start-to-start iteration interval when `pacing.type` is `random_interval`.",
		Implications: "Must be >= `min_interval_ms`.",
	},
	{
		Path:         "config.pacing.burstiness",
		WhatItDoes:   "Gamma shape parameter (`k > 0`) controlling arrival clumping when `pacing.arrival_process` is `gamma`.",
		Implications: "Open workloads only: `k < 1` creates burstier traffic clusters than Poisson (`k = 1`), while `k > 1` smooths arrivals toward constant spacing.",
	},
	{
		Path:         "config.pacing.seed",
		WhatItDoes:   "Deterministic PRNG seed governing random pacing delays and open-workload arrival processes.",
		Implications: "Set a fixed non-zero seed when you need repeatable randomized inter-arrival timings across A/B benchmark runs.",
	},
	{
		Path:         "config.pacing.rate_stages",
		WhatItDoes:   "Time-bounded TPS stages (`duration` and target rate) defining multi-step arrival ramps for rate-driven workloads.",
		Implications: "Replaces constant `config.pacing.tps` with stepped soak/spike profiles inside a single script or plan configuration.",
	},
	{
		Path:         "config.pacing.quota.tpm",
		WhatItDoes:   "Target tokens-per-minute quota ceiling for AI/LLM gateway load shaping.",
		Implications: "Works with `estimated_tokens_per_request` and `adaptive_aimd` to drive right up to tenant TPM quotas without triggering cascading 429 storms unless desired.",
	},
	{
		Path:         "config.pacing.quota.rpm",
		WhatItDoes:   "Target requests-per-minute quota ceiling for rate-limited LLM or API endpoints.",
		Implications: "Enforced alongside `tpm`; whichever bucket fills first governs request admission.",
	},
	{
		Path:         "config.pacing.quota.estimated_tokens_per_request",
		WhatItDoes:   "Initial prompt+completion token reservation deducted from the TPM bucket before the response returns.",
		Implications: "Set close to your dataset's average total tokens so initial burst admission does not overshoot TPM quotas.",
	},
	{
		Path:         "config.pacing.quota.burst_tokens",
		WhatItDoes:   "Maximum burst token capacity stored in the client-side TPM token bucket.",
		Implications: "Keep tight for strict per-second provider limiters; allow higher values when testing short burst absorption.",
	},
	{
		Path:         "config.pacing.quota.default_tokens",
		WhatItDoes:   "Fallback per-request token count used when `estimated_tokens_per_request` is 0 (falls back to 1000 when both are 0).",
		Implications: "Prevents zero-cost token accounting if prompt estimation metadata is missing.",
	},
	{
		Path:         "config.pacing.quota.headroom_ratio",
		WhatItDoes:   "Fraction of configured TPM/RPM limits targeted (for example `0.90` for 90%; 0 targets 100%).",
		Implications: "Leaving a 5–10% safety margin helps avoid jitter-induced HTTP 429 throttling against shared tenant limits.",
	},
	{
		Path:         "config.browser.session.start_gap_ms",
		WhatItDoes:   "Stagger delay in milliseconds separating startup of individual browser observers across generators.",
		Implications: "Reduces simultaneous Chromium launch CPU spikes and SSO login storms at test start.",
	},

	// --- transport_connections ---
	{
		Path:         "config.http.ip_version",
		WhatItDoes:   "Restricts outbound HTTP TCP/UDP dialing to IPv4, IPv6, or system auto-selection.",
		Implications: "Pin `ipv4` if dual-stack generators hit broken AAAA DNS records inside an IPv4-only test environment.",
		OptionNotes: map[string]string{
			"auto": "Uses Go's dual-stack Happy Eyeballs dialing across IPv4 and IPv6 addresses.",
			"ipv4": "Forces IPv4 (`tcp4`/`udp4`) resolution and sockets only.",
			"ipv6": "Forces IPv6 (`tcp6`/`udp6`) resolution and sockets only.",
		},
	},
	{
		Path:         "config.http.receive_buffer_bytes",
		WhatItDoes:   "Configures the per-read buffer size in bytes used when streaming and draining HTTP response bodies (0 uses default).",
		Implications: "Raise cautiously for multi-megabyte downloads; oversized buffers increase memory per concurrent VUser.",
	},
	{
		Path:         "config.http.page_timeout_ms",
		WhatItDoes:   "Aggregate deadline in milliseconds covering a primary HTML request plus all discovered embedded sub-resources.",
		Implications: "0 defers strictly to per-request `request_timeout_ms`; set an explicit page budget when large static assets must not stall page SLA completion.",
	},
	{
		Path:         "config.http.challenge_delay_ms",
		WhatItDoes:   "Artificial pause in milliseconds before retrying with credentials after an HTTP 401/407 authentication challenge.",
		Implications: "Useful for simulating interactive auth negotiation delays or avoiding rate-limit triggers on strict identity providers.",
	},
	{
		Path:         "config.http.quic.handshake_timeout_ms",
		WhatItDoes:   "Maximum wait time in milliseconds for a TLS 1.3 QUIC handshake on HTTP/3 (`auto`/`h3`) requests (default 5000 ms).",
		Implications: "If QUIC handshakes fail (e.g., UDP blocked), requests count toward QUIC failures and fall back according to `config.http.version` and `broken_ttl_ms`.",
	},
	{
		Path:         "config.http.quic.max_idle_timeout_ms",
		WhatItDoes:   "Maximum idle time in milliseconds before an unused HTTP/3 QUIC connection closes (default 30000 ms).",
		Implications: "Raise when long VUser think times exceed 30 s so warm QUIC sessions remain reusable across actions.",
	},
	{
		Path:         "config.http.quic.keep_alive_ms",
		WhatItDoes:   "Interval in milliseconds for QUIC PING keep-alive frames on idle HTTP/3 connections (0 disables pings).",
		Implications: "Useful across aggressive NAT/firewall gateways that drop idle UDP mappings; adds light packet traffic.",
	},
	{
		Path:         "config.http.quic.alt_svc_cache",
		WhatItDoes:   "Controls whether HTTP/3 `Alt-Svc` upgrade discoveries persist for the VUser lifetime or reset every iteration.",
		Implications: "Choose `per_iteration` when modeling cold first-time browser users landing on HTTP/2 before discovering HTTP/3.",
		OptionNotes: map[string]string{
			"per_vuser":     "Retains discovered HTTP/3 `Alt-Svc` endpoints across iterations for that VUser.",
			"per_iteration": "Clears `Alt-Svc` knowledge at the start of every iteration.",
		},
	},
	{
		Path:         "config.http.quic.broken_ttl_ms",
		WhatItDoes:   "Cooldown duration in milliseconds before retrying HTTP/3 against an origin whose QUIC handshake failed (default 300000 ms, 5 min).",
		Implications: "Prevents every subsequent request from wasting `handshake_timeout_ms` on blocked UDP ports while still allowing recovery.",
	},
	{
		Path:         "config.browser.quic",
		WhatItDoes:   "Enables or disables Chromium's HTTP/3 QUIC transport inside real-browser observers.",
		Implications: "Set to `off` when troubleshooting captive firewalls or comparing pure TCP/HTTP2 browser timings.",
		OptionNotes: map[string]string{
			"auto": "Allows Chromium to negotiate HTTP/3 QUIC normally when advertised by the server.",
			"off":  "Disables QUIC in Chromium (`--disable-quic`) so traffic stays over HTTP/2 or HTTP/1.1.",
		},
	},
	{
		Path:         "config.websocket.read_timeout_ms",
		WhatItDoes:   "Maximum wait in milliseconds for reading a WebSocket frame or response (default 30000 ms).",
		Implications: "Raise if server push intervals or chat/streaming replies legitimately pause beyond 30 seconds.",
	},
	{
		Path:         "config.websocket.write_timeout_ms",
		WhatItDoes:   "Maximum wait in milliseconds when transmitting an outbound WebSocket frame (default 10000 ms).",
		Implications: "Prevents slow-consumer backpressure from stalling VUsers indefinitely.",
	},
	{
		Path:         "config.websocket.max_message_size",
		WhatItDoes:   "Maximum inbound WebSocket message payload size in bytes (default 1048576 bytes, 1 MiB).",
		Implications: "Increase carefully for large real-time payloads; larger limits raise worst-case buffer memory per connection.",
	},
	{
		Path:         "config.websocket.compression",
		WhatItDoes:   "Negotiates RFC 7692 `permessage-deflate` compression during the WebSocket handshake.",
		Implications: "Saves network bandwidth for repetitive JSON frames at the cost of extra generator CPU per message.",
	},
	{
		Path:         "config.websocket.reconnect",
		WhatItDoes:   "Automatically re-establishes the WebSocket connection if a socket drops mid-iteration (default enabled).",
		Implications: "Disable when testing resilience or when a dropped WebSocket session should immediately fail the step instead of transparently reconnecting.",
	},
	{
		Path:         "config.grpc.max_recv_msg_size",
		WhatItDoes:   "Maximum inbound gRPC payload size in bytes (unset or 0 uses and caps at 8388608 bytes, 8 MiB).",
		Implications: "Ensures oversized server responses fail cleanly rather than exhausting generator heap memory.",
	},
	{
		Path:         "config.grpc.timeout_ms",
		WhatItDoes:   "Default per-RPC deadline in milliseconds for gRPC unary and streaming calls (default 30000 ms).",
		Implications: "Propagated as the gRPC request deadline (`grpc-timeout`), letting servers abort stale work cleanly.",
	},
	{
		Path:         "config.java_vuser.max_processes",
		WhatItDoes:   "Operator-governed ceiling on concurrent JVM processes spawned on a generator (`APEXLOAD_JAVA_VUSER_*`).",
		Implications: "Read-only in replay: generator operators enforce host capacity via environment configuration rather than script JSON.",
	},
	{
		Path:         "config.java_vuser.jvm_sharing",
		WhatItDoes:   "Determines whether each Java VUser gets its own OS JVM process or multiplexes inside shared JVMs (default `dedicated`).",
		Implications: "Shared JVMs reduce memory usage substantially, provided user Java code does not mutate static globals across VUsers and `run_logic.action_sequence` is empty.",
		OptionNotes: map[string]string{
			"dedicated": "Spawns an isolated JVM process per VUser for strict static/heap isolation.",
			"shared":    "Pools VUsers sequentially/cooperatively across shared JVM processes.",
			"threads":   "Executes multiple Java VUsers as threads inside shared JVM processes.",
		},
	},
	{
		Path:         "config.java_vuser.startup_timeout_ms",
		WhatItDoes:   "Maximum wait in milliseconds for JVM launch and `vuser_init` completion (unset/0 imposes no startup cap).",
		Implications: "Set an explicit startup timeout in CI so hung class initializers fail promptly.",
	},
	{
		Path:         "config.java_vuser.action_timeout_ms",
		WhatItDoes:   "Maximum execution deadline in milliseconds per Java VUser action dispatch (default 30000 ms).",
		Implications: "Raise for slow legacy enterprise SDK calls, or lower to surface deadlocks quickly.",
	},
	{
		Path:         "config.java_vuser.vusers_per_jvm",
		WhatItDoes:   "Upper cap on VUsers multiplexed into a single shared JVM process when `jvm_sharing` is `shared` or `threads`.",
		Implications: "Balances JVM heap footprint against GC pause blast radius per process.",
	},
	{
		Path:         "config.database.max_open_conns",
		WhatItDoes:   "Upper limit on open connections in Go's `database/sql` pool (unset/0 is unlimited).",
		Implications: "Essential for high-VUser DB tests so 500 VUsers share a bounded connection pool rather than exhausting PostgreSQL `max_connections`.",
	},
	{
		Path:         "config.database.max_idle_conns",
		WhatItDoes:   "Maximum idle connections retained warm in the SQL pool between queries (unset/0 keeps Go default).",
		Implications: "Align closely with `max_open_conns` to avoid continuous TCP/TLS teardown and reconnect churn under fluctuating concurrency.",
	},
	{
		Path:         "config.database.conn_max_lifetime_ms",
		WhatItDoes:   "Maximum age in milliseconds before a pooled SQL connection is retired and replaced (unset/0 never expires by age).",
		Implications: "Set slightly below upstream firewall, PgBouncer, or cloud load balancer idle-drop timeouts.",
	},
	{
		Path:         "config.database.query_timeout_ms",
		WhatItDoes:   "Default query context cancellation timeout in milliseconds (default 30000 ms).",
		Implications: "Prevents runaway analytical queries or lock waits from hanging VUsers indefinitely.",
	},
	{
		Path:         "config.network.timeout_ms",
		WhatItDoes:   "Default connect, read, and write deadline in milliseconds for raw network protocol sockets (default 30000 ms).",
		Implications: "Tighten for fast internal TCP health tests or raise for large FTP/LDAP payloads.",
	},
	{
		Path:         "config.appium.session_timeout_ms",
		WhatItDoes:   "Maximum time in milliseconds allowed to reserve a device and launch an Appium WebDriver session (default 180000 ms).",
		Implications: "Mobile clouds commonly need 60–180 seconds. The first start on an iPad also builds a helper app (WebDriverAgent): use 600000 (10 minutes, the longest allowed) for it, and go back to the default for later starts. On your own Appium server APEX also gives the XCUITest driver two fifths of this time as appium:wdaLaunchTimeout, its limit for that build (it really waits about twice that value, or longer), unless your capabilities set it. Opening time counts as the group's run time.",
	},
	{
		Path:         "config.appium.provider.name",
		WhatItDoes:   "Names where the device lives. `generic` opens the session with the server URL and capabilities exactly as written; `local` does the same for a lab device, emulator or simulator the lab owner runs next to the generator, and marks the session local. `browserstack` and `kobiton` open the session on that device cloud, with the settings in `config.appium.provider.options`.",
		Implications: "The run report lists each device VUser's provider, device model and OS version, read from what the Appium server answered, and a device tag: 6 hex characters of a SHA-256 hash over a fixed prefix and the udid the server reported, so two devices of one model and OS version stay apart. The udid, serial and device name are never kept; a long udid cannot be recovered from the tag, but a short, predictable one (an emulator-5554 serial, a wireless adb ip:port) can be guessed. An emulator serial is unique only on its own host, so the first emulator on every Appium host gets the same tag; a wireless adb device's tag changes when it reconnects on a new port. Two devices can rarely share a tag. The generator starts no Appium server or emulator itself. A script that sets a provider needs a generator that advertises device_observer_v1.",
		OptionNotes: map[string]string{
			"generic":      "The default: the session opens as the script writes it.",
			"local":        "A lab device, emulator or simulator beside the generator; device sources that need local access may be tried. An iOS script must name its iPad or simulator by udid.",
			"browserstack": "BrowserStack App Automate. Not yet verified on a live account.",
			"kobiton":      "The Kobiton cloud. Not yet verified on a live account; reach a standalone Kobiton portal with generic.",
		},
	},
	{
		Path:         "config.appium.provider.options",
		WhatItDoes:   "The device cloud's session settings, as a map. `browserstack` takes device, os_version, project, build, name, video, device_logs, network_logs and idle_timeout_seconds (1 to 300; the cloud ends a session after 90 idle seconds unless set). `kobiton` takes device, os_version, device_group (ANY, ORGANIZATION or KOBITON), runtime (xium, appium, appium2, appium3 or appium4), name and description. An option the provider does not have is refused, and {{secret.NAME}} is the only reference resolved in one.",
		Implications: "The options become capabilities, and what the script writes in `config.appium.capabilities` wins over them. `config.appium.server_url` must be the cloud's own https hub with the account's user name and access key as user info, written as {{secret.NAME}} references: the same credentials read the session's details and recording from the cloud's API, and go to no other host. With `config.appium.evidence.video` on, the cloud's own recording is fetched when the virtual user ends, waiting up to two minutes for all its sessions together; the cloud keeps its copy under its own retention, even when the run withholds it because a secret was typed. A governed run fetches it only when its target policy also allows the cloud's API and download hosts. A script that sets a cloud or an option needs a generator that advertises device_cloud_v1. Both adapters are written from the clouds' public documentation and tested against fake servers only.",
	},
	{
		Path:         "config.appium.devices",
		WhatItDoes:   "Lists the devices one group measures at the same time. Each entry is an object with one or more of `name`, `platform_version`, `udid` and `group`, and each VUser opens the entry at its own position, so the group has as many VUsers as the list has entries (at most 20). `generic` and `local` take name, platform_version and udid (sent as `appium:deviceName`, `appium:platformVersion` and `appium:udid`), `browserstack` takes name and platform_version, and `kobiton` takes all four; `group` is ANY, ORGANIZATION or KOBITON. A field the provider cannot use is refused. {{secret.NAME}} is the only reference resolved in an entry.",
		Implications: "Leave the group's VUser count out, or make it the list's length. The list chooses the device, so it is refused beside a udid, deviceName or avd in `config.appium.capabilities` (a cloud's own options map included) or a device in `config.appium.provider.options`; a platformVersion there is the default of entries that set none. On `browserstack`, which opens a device by its name, an entry without a name takes the deviceName (or option device) the script holds, and is refused when it holds none. Two entries may not name one udid. On a device cloud they may otherwise be equal, which means any two such devices. A plain Appium server opens the first attached Android phone for an entry without a udid, so on `local` a list of two or more Android devices needs a udid on every entry, and any iOS list does, because Appium may open a simulator instead; on `generic`, a session that lands on a phone another VUser of the group already has fails. The list cannot be used with control_parallel steps, whose branches would open more sessions, with an open workload, or with stages on its own group, and it cannot change while the group runs. An override replaces the whole list, and an empty one removes it. A udid stays in the script: results name a device by its tag or by its position in the list. A script with a list needs a generator that advertises device_matrix_v1.",
	},
	{
		Path:         "config.appium.app.ref",
		WhatItDoes:   "Names the app build the device session opens, as `appium:app`. On `browserstack` it is `bs://<id>` or the app's custom id, on `kobiton` `kobiton-store:<app id>` or `kobiton-store:v<version id>`; with `generic` and `local` it is a path or URL the Appium server can read. {{secret.NAME}} is the only reference resolved in it.",
		Implications: "An app that `config.appium.capabilities` names wins, even when it is another one, so remove it there before you set or override this. A reference the server or cloud no longer has fails the session when it opens, and the error names the reference. The run report shows a URL without its user info and query, and a path as its file name. Not together with `config.appium.app.file`; an override of the reference replaces the script's file for that run. A script that sets any `config.appium.app` key needs a generator that advertises device_app_v1.",
	},
	{
		Path:         "config.appium.app.file.file_name",
		WhatItDoes:   "An .apk or .ipa of at most 256 MiB uploaded to the project. The controller sends it to the script's device cloud after the run is admitted and before any generator starts, once per account and file however many groups and devices use it, and the sessions open the reference the cloud answers.",
		Implications: "Only `browserstack` and `kobiton` take uploads; with `generic` or `local`, put the file where the Appium server can read it and use `config.appium.app.ref`. The file goes only to the provider the script names. Its size and SHA-256 are checked as it is sent: a file that changed or is missing fails the run before it starts, as a refused upload does. A governed run needs the cloud's API host in its target policy (and for kobiton the host of the upload link). Uploading follows the clouds' public documentation and is tested against fake servers only.",
	},
	{
		Path:         "config.appium.app.file.storage_ref",
		WhatItDoes:   "Names the app file in this controller's storage, in the script's own project.",
		Implications: "The app upload answers it; do not write it by hand. A file of another project is refused.",
	},
	{
		Path:         "config.appium.app.file.sha256",
		WhatItDoes:   "The app file's SHA-256 in lowercase hex, as the upload answered it.",
		Implications: "The controller checks it while it sends the file, and the provider never receives the whole of a file that differs. The run's provenance records it.",
	},
	{
		Path:         "config.appium.app.file.size_bytes",
		WhatItDoes:   "The app file's size in bytes, as the upload answered it.",
		Implications: "At most 268435456 (256 MiB). Checked with the SHA-256 as the file is sent.",
	},
	{
		Path:         "config.appium.app.id",
		WhatItDoes:   "The app's bundle id (iOS) or package name (Android), such as com.example.shop.",
		Implications: "An app launch step without a bundle_id, crash detection and the app metrics use it when the capabilities name no appium:appPackage (Android) or appium:bundleId. It does not open the app: without appium:bundleId, an app file or a step that opens the app, an iPad session starts on the Home screen. Plain text only: the run report shows it.",
	},
	{
		Path:         "config.appium.app.version",
		WhatItDoes:   "The app's version as your pipeline knows it, for the run report and baselines.",
		Implications: "It is used only when nothing better is found: the device cloud's session details come first, then the version and build the device reports (Android with the `local` provider and mobile: shell; a real iPad on your own Appium server), then this. For a real iPad whose app an app file and appium:noReset keep, this is not used: the version is unknown unless the iPad answers. The report says which one it was. Plain text only, at most 64 characters.",
	},
	{
		Path:         "config.appium.app.build",
		WhatItDoes:   "The app's build number as your pipeline knows it, for the run report and baselines.",
		Implications: "Used with `config.appium.app.version`, under the same rule: a version from the provider or device replaces both.",
	},
	{
		Path:         "config.appium.timing.settle",
		WhatItDoes:   "How taps and app launches are timed. `auto` times each tap until the next screen is ready: until the element named in the step's \"Next screen's element\" field (params.ready) is found, or else until the screen changes and stops changing; an app launch only when it names one. `stable` does the same. `none` times the whole step, as before settle timing.",
		Implications: "A settled step's time is what a person waited for: from sending the command to the first screen read showing the settled state, less one Appium server round trip. Finding the element first, the server round trip and the reads that confirm the screen stayed the same are left out of the step and of the transactions around it. The screen read just before the command is the one the step leaves: it must change before stability counts, so a tap that leaves the screen exactly as it was while it waits on a slow backend is not taken as settled. Any visible change counts as the next screen, though (a button the tap disables, an inline status label, focus or a ticked box), so fill in Next screen's element (params.ready) on any tap that waits on a backend. A step whose screen never changes in its wait fails as a timeout, since a backend slower than the wait must not read as fast: set params.settle none on a step that leaves the screen as it is, such as a tap on the selected tab. A screen that never stops changing (a carousel, a clock, or a spinner with the screenshot probe) never settles and fails the step as a timeout, which is not retried, since the tap was carried out: name the element that shows the screen is ready in params.ready. A spinner APEX recognizes (an Android ProgressBar reporting 0 or an empty level, or an iOS activity indicator that is turning: one with the value 0, or a label that says 'halted' such as 'Progress halted', is stopped) is a loading screen, never the settled one; other loading animations (pull-to-refresh, Lottie, skeleton shimmer, Flutter) look like a still screen and settle the step, so use params.ready on them; a spinner followed by the same screen is timed to that screen's return, whether it was a refresh or a failed request. A progress bar showing a level is screen content, so one that pauses mid-load for the window settles the step; name the loaded screen's element in params.ready for such screens. App launches are timed this way only when they name their ready element; name one only the next screen has. Typing and mobile commands can settle with params.settle; waits, screenshots and closing an app always time the whole step.",
		OptionNotes: map[string]string{
			"auto":   "The default: taps, and app launches that name a next screen's element, wait for the next screen.",
			"stable": "The same as auto.",
			"none":   "Steps are timed whole, as before settle timing, except a step whose own params.settle or params.ready asks to settle.",
		},
	},
	{
		Path:         "config.appium.timing.stable_ms",
		WhatItDoes:   "How long, in milliseconds, the screen must read the same for a stable settle to count it as ready (default 500 ms, at most 60000).",
		Implications: "The window itself is not counted in the step's time: the step ends at the first read of the final screen. A longer window tolerates slow, staged screens; a shorter one ends steps sooner but may count a screen that is still loading as ready.",
	},
	{
		Path:         "config.appium.timing.probe",
		WhatItDoes:   "What a stable settle compares between reads: the app's page source (the default) or screenshots.",
		Implications: "A page-source read took about 95 ms on a lab emulator and a screenshot about 150 ms, so the screen is observed every 100 to 200 ms locally and less often on a device cloud. Use screenshots for apps whose page source does not change with what is drawn, such as games or canvas views.",
		OptionNotes: map[string]string{
			"source":     "The default: compare the view hierarchy.",
			"screenshot": "Compare screenshots; slower reads, but sees what is drawn, including what moves on its own (a blinking cursor, the status-bar clock), which can keep a screen from ever settling.",
		},
	},
	{
		Path:         "config.appium.timing.hub_correction",
		WhatItDoes:   "Subtracts the Appium server round trip from each settled step's time. The round trip is the median of three status calls, measured when the session opens and at the start of each iteration.",
		Implications: "A step's raw time includes the command travelling to the device and the last screen read travelling back, one round trip in all. Without the correction a distant device cloud adds its network latency to every step. When the round trip is larger than the raw time, the step reports 0 with the warning appium_hub_rtt_exceeds_ui, and the correction is unreliable for it.",
	},
	{
		Path:         "config.appium.metrics.enabled",
		WhatItDoes:   "Samples the app's CPU, memory (PSS), the battery level and temperature, network bytes and frame statistics while the device session runs. Unset, it is on for every provider but generic; set it to turn sampling on or off for any.",
		Implications: "Each metric keeps the first source that works when the session opens, and the device session record (device_observer evidence, metric_sources) names it, or says why the metric is unavailable. Memory, battery and network come from Appium's mobile: getPerformanceData and mobile: batteryInfo. CPU (top), frames (dumpsys gfxinfo) and battery temperature (dumpsys thermalservice) need mobile: shell, which APEX sends only with the local and kobiton providers; a local Appium must be started with --allow-insecure=uiautomator2:adb_shell. Memory, CPU and frames are the app's own (appium:appPackage, else the app in front when the session opened); battery and network are the whole device's. Network bytes are the change since the previous sample, from Android's recorded statistics, which it updates in steps rather than live. iOS reports almost nothing: each missing metric says why. A source that fails three samples in a row is not tried again, and when three sample rounds in a row take more than 500 ms of commands, the third round's slowest optional source is dropped for the rest of the session (memory is never dropped).",
	},
	{
		Path:         "config.appium.metrics.interval_ms",
		WhatItDoes:   "How often a device sample is due, in milliseconds (default 5000; from 1000 to 600000, so at most once a second and at least once every 10 minutes).",
		Implications: "A WebDriver session takes one command at a time, so samples are taken only in the gaps between steps (think time, pacing, iteration boundaries). A tick that falls inside a step makes a sample owed: the next step or iteration start takes it before its own first command, so steps that run back to back still get a sample per tick, on average one per interval (each up to half an interval plus a step's length late, never two within half an interval, and at most one owed at a time). A step that waits for a sample, owed or already running, starts its clock at its own first command, so the wait (step_wait_ms) is left out of the step, its transactions and its iteration: the observer's journey slows by up to one sample round per interval, its measured times do not. Each step result reports the session's sample count and the ticks that got no sample.",
	},
	{
		Path:         "config.appium.evidence.relaunch_after_crash",
		WhatItDoes:   "Starts the app again (mobile: activateApp) before the step that follows a crash or not-responding event, so the rest of the iteration runs against a live app.",
		Implications: "The relaunch happens before the step's clock starts and is left out of the transactions around it; it is never counted as an app launch measurement. Set false to leave the app as the crash left it, for example when the script's next step starts the app itself. A step that launches, activates or closes the app is never preceded by a relaunch. A start that fails is tried again before a later step, three times in all.",
	},
	{
		Path:         "config.appium.evidence.video",
		WhatItDoes:   "Records each device session's screen through Appium (start and stop screen recording) into the run archive as MP4 segments, and keeps a screenshot of every failed step.",
		Implications: "A segment is cut only between steps, and the cut is left out of the step's time. Each segment carries an index from each step to its offset in the video. Limits: 64 MiB per segment, 256 MiB per session, 1 GiB of device evidence per run; a segment past a limit is left out and the archive says why. On an iPad 256 MiB is only about 11 minutes of a screen that keeps moving. Recordings can show personal data, so downloading one needs editor access, and videos and screenshots can be downloaded for archive_retention.device_evidence_retention_days (7 by default) after the run. APEX then deletes the files from the run archive (it checks every hour), also the older files of runs made before this version. A device cloud whose provider records the session itself serves its own video instead. Needs a generator with device_video_v1. An iPad on your own Appium server is recorded by Apple's own screen recorder at 10 frames a second and needs a generator with device_video_ios_v1. A real iPad needs iPadOS 18 or newer, version 11.8.1 or newer of Appium's XCUITest driver (checked with 12.22.8) and a root tunnel on its Mac: run sudo appium driver run xcuitest tunnel-creation and leave it running. Without them the steps still run, and the session says why there is no video. The video shows everything on the screen, also notifications and a sign-in by hand, which APEX cannot recognize as a secret: use synthetic data. Recording may slow the iPad. Nobody has compared step times with and without it on a real iPad, and it was checked on a simulated iPad only.",
	},
	{
		Path:         "config.appium.evidence.video_segment_seconds",
		WhatItDoes:   "How long one recorded segment runs before it is cut (default 120, or 60 on an iPad of your own Appium server; from 10 to 170 seconds).",
		Implications: "The cut waits for the next gap between steps. Android's screen recorder stops by itself after 180 seconds, so a segment must stay shorter; a step that runs past that leaves the rest of its segment unrecorded, and the segment is marked partial. About 1 Mbit/s keeps a 120-second segment near 15 MB. On an iPad a screen that moves all the time was about 23 MB a minute on a simulator, and a still one far less, so a long segment can pass the limit of 64 MiB. A step is never cut: on an iPad a step longer than about 3 minutes with a screen that moves all the time can lose its whole clip as too large.",
	},
	{
		Path:         "config.appium.evidence.keep_pixels_after_sensitive_input",
		WhatItDoes:   "Keeps screenshots and video after a step types or sends a secret-store value to the device.",
		Implications: "By default, the moment a step would send a secret-store value to the device (typed text, script arguments, or capabilities other than credentials and those that only choose the device: udid, deviceName, device, avd, platformVersion, osVersion, os_version, deviceGroup), the recording is stopped before that step and no screenshot or video is kept for the rest of the virtual user's sessions; the session record says why. A secret used only in the hub URL, a provider credential or an entry of `config.appium.devices` never counts. Turning this on keeps the pixels anyway: the opt-in and the fact that a secret reached the device are recorded on the session record and in the run archive.",
	},
	{
		Path:         "config.appium.evidence.device_log",
		WhatItDoes:   "Keeps each device session's whole log (Android logcat: every process's lines, not only the app's) in the run archive, scrubbed like the rest of the run's evidence, and measures the device clock's offset from the load generator's so the log lines up with the session's steps.",
		Implications: "The log is read in the gaps between steps, where crash detection already reads it, so keeping it adds no command to a step. Each session keeps at most 16 MiB: past it the start and the end are kept and a line marks what was left out. A renewed session starts a new log. Device logs can hold personal data, so reading one in the run report or downloading it needs editor access, it is never exported, and it can be downloaded for archive_retention.device_evidence_retention_days (7 by default) like video. APEX then deletes it from the run archive. iOS sessions keep no log yet (it is read only after the app stopped, for the reason). Needs a generator with device_log_v1.",
	},
	{
		Path:         "config.appium.element_timeout_ms",
		WhatItDoes:   "Implicit wait timeout in milliseconds for locating mobile UI elements during Appium actions (default 15000 ms).",
		Implications: "Balance against step responsiveness: too small flakes slow renders; too large slows failure detection.",
	},
	{
		Path:         "config.sapgui.sync_timeout_ms",
		WhatItDoes:   "Imported timeout ceiling in milliseconds waiting for SAP GUI screen synchronization (default 30000 ms).",
		Implications: "Preserved for imported SAP GUI scripts; runtime execution of `sap_gui` is not bundled.",
	},
	{
		Path:         "config.jms.timeout_ms",
		WhatItDoes:   "Default send, receive, and request-reply wait timeout in milliseconds for JMS operations (default 5000 ms).",
		Implications: "Raise if request-reply brokers or slow consumers legitimately take more than 5 seconds.",
	},
	{
		Path:         "config.kafka.timeout_ms",
		WhatItDoes:   "Default Kafka produce and consume operation deadline in milliseconds (default 5000 ms).",
		Implications: "Also governs wait windows when polling partitions in `kafka_consume` unless overridden per step.",
	},
	{
		Path:         "config.kafka.max_message_bytes",
		WhatItDoes:   "Maximum produced Kafka record size in bytes (unset uses client max; `eventhubs` profile caps at 1048576 bytes / 1 MiB).",
		Implications: "Keep aligned with broker `message.max.bytes` so oversized synthetic records fail validation early.",
	},
	{
		Path:         "config.kafka.compression",
		WhatItDoes:   "Batch compression codec used by the Kafka producer (`none` default).",
		Implications: "Compression shrinks network bandwidth and broker disk I/O for JSON/text events at a small generator CPU cost.",
		OptionNotes: map[string]string{
			"none":   "Sends uncompressed batches (lowest client CPU).",
			"gzip":   "Highest standard compression ratio with higher CPU cost.",
			"snappy": "Fast lightweight compression common in JVM/Kafka estates.",
			"lz4":    "Very fast compression/decompression balanced for high throughput.",
			"zstd":   "Modern high-ratio compression with tunable speed/size balance.",
		},
	},
	{
		Path:         "config.kafka.producer.retries",
		WhatItDoes:   "Maximum transient produce retries attempted before failing a record batch.",
		Implications: "Higher retry counts mask brief leader elections while extending worst-case produce tail latency.",
	},
	{
		Path:         "config.kafka.producer.linger_ms",
		WhatItDoes:   "Time in milliseconds the Kafka producer waits for additional records to coalesce into one batch.",
		Implications: "0 optimizes minimal per-message latency; 5–20 ms dramatically boosts throughput for high-rate small events.",
	},
	{
		Path:         "config.kafka.producer.batch_bytes",
		WhatItDoes:   "Maximum byte size accumulated per partition batch before flushing immediately.",
		Implications: "Pairs with `linger_ms` to tune network packet efficiency versus tail latency.",
	},
	{
		Path:         "config.kafka.producer.buffer_bytes",
		WhatItDoes:   "Total in-memory buffer bytes allocated to unsent Kafka producer records.",
		Implications: "Undersized buffers block `kafka_produce` callers under broker backpressure until `admission_timeout_ms` expires.",
	},
	{
		Path:         "config.kafka.producer.admission_timeout_ms",
		WhatItDoes:   "Maximum block time in milliseconds waiting for free buffer space when the Kafka producer queue is full.",
		Implications: "Prevents stalled generators when downstream Kafka brokers stop draining batches.",
	},
	{
		Path:         "config.kafka.producer.delivery_timeout_ms",
		WhatItDoes:   "Total end-to-end deadline in milliseconds covering buffering, sends, retries, and broker acks.",
		Implications: "Should exceed `linger_ms + request_timeout_ms` to allow retries to actually execute.",
	},
	{
		Path:         "config.kafka.producer.request_timeout_ms",
		WhatItDoes:   "Maximum time in milliseconds waiting for a single Kafka broker `Produce` response.",
		Implications: "Triggers retry (when configured) or request failure if exceeded.",
	},
	{
		Path:         "config.kafka.producer.max_in_flight_requests",
		WhatItDoes:   "Maximum unacknowledged produce batches pipelined per broker connection.",
		Implications: "Higher values improve throughput over high-latency links; with `idempotence` enabled, ordering stays guaranteed up to broker limits.",
	},
	{
		Path:         "config.eventhubs.processor_max_partitions",
		WhatItDoes:   "Upper limit on concurrent partition worker goroutines per Event Hubs consumer instance (default 32).",
		Implications: "Match or exceed the target Event Hub partition count unless intentionally throttling consumer concurrency.",
	},
	{
		Path:         "config.eventhubs.timeout_ms",
		WhatItDoes:   "Default AMQP send and receive operation deadline in milliseconds for Azure Event Hubs (default 5000 ms).",
		Implications: "Raise when testing cross-region namespaces or large batch publishes.",
	},

	// --- security_proxy_auth ---
	{
		Path:         "config.http.tls.client_cert_file",
		WhatItDoes:   "Path or governed asset reference pointing to the PEM client certificate for HTTP mutual TLS (mTLS).",
		Implications: "Must be paired with `config.http.tls.client_key_file`; distributed generator pods require an uploaded governed asset reference rather than a workstation path.",
	},
	{
		Path:         "config.http.tls.client_key_file",
		WhatItDoes:   "Path or governed asset reference holding the unencrypted PEM private key matching `client_cert_file`.",
		Implications: "Marked sensitive (`secret: true`); prefer governed project secrets/assets over inline paths.",
	},
	{
		Path:         "config.http.tls.ca_cert_file",
		WhatItDoes:   "Path or asset reference to a custom PEM Certificate Authority bundle trusted in addition to system roots.",
		Implications: "Prefer pinning an internal corporate CA bundle here instead of setting `insecure_skip_verify: true`.",
	},
	{
		Path:         "config.http.proxy.pac_url",
		WhatItDoes:   "HTTP/HTTPS URL serving a Proxy Auto-Config (PAC) script when `proxy_mode` uses PAC resolution.",
		Implications: "Ensure the PAC URL itself is reachable without authentication from generator pods.",
	},
	{
		Path:         "config.http.proxy.url",
		WhatItDoes:   "Explicit outbound HTTP/HTTPS proxy URL (for example `http://proxy.corp:8080`) when `proxy_mode` is `custom` or default-routed.",
		Implications: "Must not resolve to loopback/metadata addresses blocked by SSRF protections.",
	},
	{
		Path:         "config.http.proxy.username",
		WhatItDoes:   "Username presented for `Proxy-Authorization` against an authenticated outbound HTTP proxy.",
		Implications: "Supports templating (`{{secret.*}}` / `{{env.*}}`) to keep operator accounts out of exported JSON.",
	},
	{
		Path:         "config.http.proxy.password",
		WhatItDoes:   "Password or secret reference (`{{secret.name}}`) used for outbound HTTP proxy authentication.",
		Implications: "Marked `sealed` conditional: literals must not leak into shared plans or exported archives without sealing.",
	},
	{
		Path:         "config.http.proxy.no_proxy",
		WhatItDoes:   "List of hostnames, domain suffixes, or CIDRs that bypass the configured HTTP proxy.",
		Implications: "Include internal target hosts or local mock services if external SaaS calls must traverse a proxy while internal endpoints stay direct.",
	},
	{
		Path:         "config.http.auth.username",
		WhatItDoes:   "Username used by Basic, Digest, NTLM, or Negotiate HTTP authentication.",
		Implications: "Config fields resolve only `{{secret.NAME}}` (and `{{env.KEY}}` from a run or scenario environment override); `{{data.*}}`, `{{var.*}}`, `{{param.*}}` and `{{fn.*}}` stay literal here. For a distinct account per VUser, set a step's `auth` instead.",
	},
	{
		Path:         "config.http.auth.password",
		WhatItDoes:   "Password or secret reference (`{{secret.*}}`) used for HTTP Basic/Digest/NTLM/Negotiate authentication.",
		Implications: "Use a `{{secret.*}}` reference whenever possible so credentials stay sealed and redacted from evidence.",
	},
	{
		Path:         "config.http.auth.token",
		WhatItDoes:   "Static or templated Bearer token injected into `Authorization: Bearer ...` headers.",
		Implications: "Config fields resolve only `{{secret.NAME}}` (and `{{env.KEY}}` from a run or scenario environment override), so a `{{var.*}}` token stays literal here. For short-lived OAuth tokens, extract a fresh token per VUser and send it from a step's `auth` or headers.",
	},
	{
		Path:         "config.http.auth.domain",
		WhatItDoes:   "Windows Active Directory domain name used when `config.http.auth.type` is `ntlm` or `negotiate`.",
		Implications: "Required by many legacy IIS/SharePoint intranets alongside `username` and `password`.",
	},
	{
		Path:         "config.http.auth.hosts",
		WhatItDoes:   "Optional allowlist of `host` or `host:port` origins authorized to receive `config.http.auth` credentials.",
		Implications: "Strongly recommended when pages follow cross-domain redirects or load CDN sub-resources so `Authorization` headers never leak to third parties.",
	},
	{
		Path:         "config.soap.ws_security.username_token.username",
		WhatItDoes:   "Username inserted into SOAP `wsse:Security` / `wsse:UsernameToken` XML headers.",
		Implications: "Applied automatically across SOAP actions when configured.",
	},
	{
		Path:         "config.soap.ws_security.username_token.password",
		WhatItDoes:   "Password or secret reference encoded inside the WS-Security `wsse:Password` element.",
		Implications: "Always store real service credentials via `{{secret.*}}` so XML logs remain redacted.",
	},
	{
		Path:         "config.soap.ws_security.username_token.password_type",
		WhatItDoes:   "Selects plaintext (`text`) vs hashed (`digest`) WS-Security `UsernameToken` password representation (default `text`).",
		Implications: "`digest` combines nonce + created timestamp + password SHA-1; verify which profile your SOAP gateway accepts.",
		OptionNotes: map[string]string{
			"text":   "Sends `PasswordText` inside the SOAP security header over TLS.",
			"digest": "Sends `PasswordDigest` computed with a per-request nonce and UTC creation timestamp.",
		},
	},
	{
		Path:         "config.soap.ws_security.username_token.nonce",
		WhatItDoes:   "Injects a fresh random base64 `wsse:Nonce` element into each SOAP `UsernameToken`.",
		Implications: "Typically required alongside `created` and `password_type: digest` to block replay attacks.",
	},
	{
		Path:         "config.soap.ws_security.username_token.created",
		WhatItDoes:   "Injects a `wsu:Created` UTC timestamp element inside SOAP `UsernameToken`.",
		Implications: "Ensure generator clocks stay NTP-synced within the server's clock-skew tolerance.",
	},
	{
		Path:         "config.soap.ws_security.timestamp.ttl_seconds",
		WhatItDoes:   "Sets `wsu:Timestamp` expiration lifetime in seconds whenever the `timestamp` block is present (0 uses 300 s).",
		Implications: "Remove the `timestamp` object entirely if the endpoint rejects `wsu:Timestamp` elements.",
	},
	{
		Path:         "config.grpc.plain_text",
		WhatItDoes:   "Disables TLS on gRPC connections (`WithInsecure` / `h2c`).",
		Implications: "Use only for trusted local/in-cluster plaintext services; production endpoints normally require TLS.",
	},
	{
		Path:         "config.database.dsn",
		WhatItDoes:   "Connection string or secret template used to open the target SQL database.",
		Implications: "Marked `secret: true` and `sealed: conditional`; prefer `dsn_secret` or `{{secret.*}}` so database passwords never sit unencrypted in Git.",
	},
	{
		Path:         "config.database.dsn_secret",
		WhatItDoes:   "Named project secret resolved at execution time to supply the database DSN.",
		Implications: "Recommended way to bind environment-specific PostgreSQL credentials without storing inline DSNs in script JSON.",
	},
	{
		Path:         "config.network.tls",
		WhatItDoes:   "Wraps low-level TCP/FTP/SMTP/POP3/IMAP/LDAP sockets in TLS (`FTPS`, `SMTPS`, `IMAPS`, `LDAPS`).",
		Implications: "Verify the target port expects implicit TLS rather than STARTTLS negotiation.",
	},
	{
		Path:         "config.network.username",
		WhatItDoes:   "Username or LDAP bind DN used for authenticated network subprotocols.",
		Implications: "Applies to FTP, SMTP, POP3, IMAP, and LDAP bind operations.",
	},
	{
		Path:         "config.network.password",
		WhatItDoes:   "Password or secret reference used alongside `config.network.username`.",
		Implications: "Prefer `{{secret.*}}` references over plaintext literals.",
	},
	{
		Path:         "config.browser.storage_state",
		WhatItDoes:   "Project secret name holding a Playwright `storageState` JSON snapshot (cookies + localStorage).",
		Implications: "Lets browser scripts start pre-authenticated without automating complex MFA login UIs on every VUser.",
	},
	{
		Path:         "config.browser.http_credentials.username",
		WhatItDoes:   "Username for browser-native HTTP Basic/Digest authentication popups.",
		Implications: "Avoids browser modal auth dialogs that DOM selectors cannot dismiss.",
	},
	{
		Path:         "config.browser.http_credentials.password",
		WhatItDoes:   "Password or secret reference for browser HTTP Basic/Digest auth popups.",
		Implications: "Marked `sealed: conditional`; keep sensitive credentials in project secrets.",
	},
	{
		Path:         "config.browser.http_credentials.origin",
		WhatItDoes:   "Restricts browser HTTP credentials strictly to matching scheme/host/port origins.",
		Implications: "Recommended whenever the browser navigates across multiple domains so credentials are not replayed elsewhere.",
	},
	{
		Path:         "config.browser.http_credentials.send",
		WhatItDoes:   "Controls whether browser HTTP credentials are sent preemptively or only on 401 challenge.",
		Implications: "`always` cuts a round trip on authenticated APIs, while `unauthorized` avoids leaking headers on anonymous pages.",
		OptionNotes: map[string]string{
			"":             "Uses Playwright default challenge-response behavior (`unauthorized`).",
			"unauthorized": "Sends credentials only in response to an HTTP 401 challenge.",
			"always":       "Sends Basic auth headers preemptively on matching origin requests.",
		},
	},
	{
		Path:         "config.browser.proxy.server",
		WhatItDoes:   "Outbound proxy URL (`http://host:port` or `socks5://host:port`) routed by the Chromium browser instance.",
		Implications: "Must allow CONNECT tunneling if HTTPS pages are tested.",
	},
	{
		Path:         "config.browser.proxy.bypass",
		WhatItDoes:   "Comma-separated hosts/domains bypassed by `config.browser.proxy.server`.",
		Implications: "Use for internal metrics or static origins that must connect directly.",
	},
	{
		Path:         "config.browser.proxy.username",
		WhatItDoes:   "Username passed to the browser's outbound proxy.",
		Implications: "Pairs with `config.browser.proxy.password`.",
	},
	{
		Path:         "config.browser.proxy.password",
		WhatItDoes:   "Password or secret reference passed to the browser's outbound proxy.",
		Implications: "Use `{{secret.*}}` so proxy passwords remain sealed across shared workspaces.",
	},
	{
		Path:         "config.browser.client_certificates",
		WhatItDoes:   "Origin-scoped PEM mTLS client certificate bindings attached to Playwright browser contexts.",
		Implications: "Required for browser journeys targeting mutual-TLS portals or corporate smart-card test certs.",
	},
	{
		Path:         "config.browser.review_policy.allow_reviewed_javascript",
		WhatItDoes:   "Permits execution of `browser_evaluate` steps explicitly marked as operator-reviewed.",
		Implications: "Blocked by default as a defense-in-depth safeguard against arbitrary JavaScript injection from untrusted imports.",
	},
	{
		Path:         "config.browser.review_policy.allow_review_required",
		WhatItDoes:   "Permits execution of imported browser steps flagged as `review_required`.",
		Implications: "Keep disabled until imported steps (such as complex selectors or evaluate snippets) have been inspected and signed off.",
	},
	{
		Path:         "config.browser.session.strategy",
		WhatItDoes:   "Defines how each browser observer acquires an authenticated application session before actions start.",
		Implications: "Choose pre-seeded pools or JWT bridges over UI `login_steps` when running MFA-protected or rate-limited portals.",
		OptionNotes: map[string]string{
			"":                   "Runs steps as authored with no managed session bootstrap.",
			"storage_state_pool": "Draws pre-authenticated `storageState` sessions from `session.identities` per observer.",
			"salesforce_jwt":     "Exchanges a JWT bearer assertion for a Salesforce UI frontdoor session before navigating.",
			"login_steps":        "Runs scripted login steps to establish session cookies prior to measured transactions.",
		},
	},
	{
		Path:         "config.browser.session.identities",
		WhatItDoes:   "Pool of per-observer browser identities (username, password secret, or storageState secret).",
		Implications: "Assign at least as many distinct identities as concurrent observers if the target portal enforces single-active-session rules.",
	},
	{
		Path:         "config.browser.session.preflight_url",
		WhatItDoes:   "Authenticated destination opened before test actions to confirm the observer session is valid.",
		Implications: "Fails fast before measurement if pooled cookies expired or JWT exchange failed.",
	},
	{
		Path:         "config.browser.session.jwt.login_url",
		WhatItDoes:   "OAuth 2.0 token endpoint base URL used when `session.strategy` is `salesforce_jwt`.",
		Implications: "Must match the target sandbox or My Domain login host (typically HTTPS).",
	},
	{
		Path:         "config.browser.session.jwt.client_id",
		WhatItDoes:   "Connected App OAuth Consumer Key (`iss` claim) or secret reference for `salesforce_jwt`.",
		Implications: "The Connected App must pre-authorize the target user profiles/permission sets.",
	},
	{
		Path:         "config.browser.session.jwt.private_key",
		WhatItDoes:   "Project secret holding the PEM RSA private key matching the certificate uploaded to the Connected App.",
		Implications: "Never paste raw private keys into JSON; reference a sealed project secret.",
	},
	{
		Path:         "config.browser.session.jwt.audience",
		WhatItDoes:   "Explicit JWT `aud` claim overriding `login_url` (e.g., `https://test.salesforce.com`) when My Domain is active.",
		Implications: "Salesforce frequently validates `aud` against `login.salesforce.com` or `test.salesforce.com` even when calling a My Domain token endpoint.",
	},
	{
		Path:         "config.browser.session.jwt.start_url",
		WhatItDoes:   "Relative landing path opened via frontdoor authentication right after JWT token exchange.",
		Implications: "Use a lightweight landing page to keep session bootstrap fast.",
	},
	{
		Path:         "config.sapgui.username",
		WhatItDoes:   "SAP GUI logon username preserved on imported SAP scripts.",
		Implications: "Informational/import field; execution of `sap_gui` requires a future protocol runner.",
	},
	{
		Path:         "config.sapgui.password",
		WhatItDoes:   "Password or secret reference for SAP GUI logon.",
		Implications: "Replace recorded plaintext values with a `{{secret.*}}` reference before sharing scripts.",
	},
	{
		Path:         "config.jms.username",
		WhatItDoes:   "Username sent during JMS broker authentication (AMQP SASL or sidecar client).",
		Implications: "Pairs with `config.jms.password`.",
	},
	{
		Path:         "config.jms.password",
		WhatItDoes:   "Password or secret reference (`{{secret.*}}`) for JMS broker authentication.",
		Implications: "Keep broker passwords in project secrets rather than inline script literals.",
	},
	{
		Path:         "config.jms.tls.ca_cert_secret",
		WhatItDoes:   "Name of a project secret holding the custom PEM root CA certificate for JMS TLS.",
		Implications: "Prefer pinning broker CA certificates here over disabling certificate validation.",
	},
	{
		Path:         "config.jms.tls.trust_store_ref",
		WhatItDoes:   "Governed trust-store asset reference used when authenticating JMS TLS connections.",
		Implications: "Useful for sidecar or JKS/PKCS12 broker trust chains imported from JMeter.",
	},
	{
		Path:         "config.jms.tls.insecure_skip_verify",
		WhatItDoes:   "Disables TLS certificate verification for JMS broker connections.",
		Implications: "Use strictly in non-production test environments with self-signed broker certificates.",
	},
	{
		Path:         "config.kafka.security_protocol",
		WhatItDoes:   "Transport encryption and authentication mode used with Kafka brokers (default `plaintext`).",
		Implications: "Production clusters typically require `ssl` or `sasl_ssl`.",
		OptionNotes: map[string]string{
			"plaintext":      "Unencrypted TCP without SASL authentication (local/dev clusters only).",
			"ssl":            "TLS-encrypted transport (supports custom CA and mTLS client certificates).",
			"sasl_plaintext": "SASL authentication over unencrypted TCP.",
			"sasl_ssl":       "TLS-encrypted transport paired with SASL authentication (recommended for managed Kafka/Event Hubs).",
		},
	},
	{
		Path:         "config.kafka.sasl_mechanism",
		WhatItDoes:   "SASL authentication mechanism negotiated when `security_protocol` uses SASL.",
		Implications: "Must match the broker's enabled listener (`plain`, SCRAM-SHA, or `oauthbearer`).",
		OptionNotes: map[string]string{
			"":              "Leaves SASL disabled (unless `security_protocol` implies one).",
			"plain":         "Simple username/password PLAIN SASL (pair with `sasl_ssl`).",
			"scram-sha-256": "Challenge-response SCRAM-SHA-256 authentication.",
			"scram-sha-512": "Challenge-response SCRAM-SHA-512 authentication.",
			"oauthbearer":   "OAuth 2.0 bearer token SASL flow (supported for client-credentials and Event Hubs Azure AD).",
		},
	},
	{
		Path:         "config.kafka.sasl_username",
		WhatItDoes:   "Username presented for SASL PLAIN or SCRAM Kafka authentication.",
		Implications: "For Azure Event Hubs Kafka endpoint using connection strings, this is `$ConnectionString`.",
	},
	{
		Path:         "config.kafka.sasl_password",
		WhatItDoes:   "Password, API secret, or connection string for Kafka SASL (`{{secret.*}}` supported).",
		Implications: "Alternatively reference a named secret via `sasl_password_secret`.",
	},
	{
		Path:         "config.kafka.sasl_password_secret",
		WhatItDoes:   "Logical project secret name resolved at execution time for the Kafka SASL password.",
		Implications: "Keeps broker credentials isolated per environment and outside script JSON.",
	},
	{
		Path:         "config.kafka.oauth_scope",
		WhatItDoes:   "Target OAuth resource scope requested when using `sasl_mechanism: oauthbearer` with the `eventhubs` profile.",
		Implications: "Defaults appropriately for Azure Event Hubs managed identity when using `config.kafka.profile: eventhubs`.",
	},
	{
		Path:         "config.kafka.oauth.mode",
		WhatItDoes:   "OAuth 2.0 token acquisition flow used by `sasl_mechanism: oauthbearer`.",
		Implications: "Supports automated client-credentials grant without manual token rotation.",
		OptionNotes: map[string]string{
			"client_credentials": "Exchanges OAuth client_id and client_secret at `token_url` for bearer tokens.",
		},
	},
	{
		Path:         "config.kafka.oauth.authentication_method",
		WhatItDoes:   "Controls how OAuth client credentials are encoded when posting to `token_url`.",
		Implications: "Choose `client_secret_post` if your IdP expects form fields instead of HTTP Basic auth.",
		OptionNotes: map[string]string{
			"":                    "Uses standard HTTP Basic authentication (`client_secret_basic`).",
			"client_secret_basic": "Sends client_id and client_secret in an HTTP `Authorization: Basic` header.",
			"client_secret_post":  "Sends client_id and client_secret inside the `application/x-www-form-urlencoded` body.",
			"kafka_3_3_1_basic":   "Applies legacy Kafka 3.3.1 client-credentials Basic encoding compatibility.",
		},
	},
	{
		Path:         "config.kafka.oauth.token_url",
		WhatItDoes:   "OAuth 2.0 token endpoint URL queried for Kafka `oauthbearer` access tokens.",
		Implications: "Must be HTTPS (unless explicitly permitted for local mocks) and reachable from generators.",
	},
	{
		Path:         "config.kafka.oauth.client_id",
		WhatItDoes:   "OAuth 2.0 client identifier for Kafka `oauthbearer` token requests.",
		Implications: "Bind client secret via `client_secret_ref` or `{{secret.*}}`.",
	},
	{
		Path:         "config.kafka.oauth.client_secret",
		WhatItDoes:   "OAuth 2.0 client secret value or secret template for Kafka `oauthbearer`.",
		Implications: "Prefer `client_secret_ref` so secrets remain managed at the project level.",
	},
	{
		Path:         "config.kafka.oauth.client_secret_ref",
		WhatItDoes:   "Logical project secret name storing the OAuth 2.0 client secret for Kafka `oauthbearer`.",
		Implications: "Recommended over inline secrets for shared repositories and scenario plans.",
	},
	{
		Path:         "config.kafka.oauth.scope",
		WhatItDoes:   "Space-separated OAuth 2.0 `scope` parameter included in client-credentials token requests.",
		Implications: "Ensure the requested scope grants Kafka cluster produce/consume permissions.",
	},
	{
		Path:         "config.kafka.tls.min_version",
		WhatItDoes:   "Minimum TLS protocol version accepted on Kafka broker sockets (default `1.2`).",
		Implications: "Enforce `1.3` when validating brokers configured strictly for TLS 1.3.",
		OptionNotes: map[string]string{
			"1.2": "Allows TLS 1.2 or higher during broker handshakes.",
			"1.3": "Requires TLS 1.3 exclusively for Kafka broker connections.",
		},
	},
	{
		Path:         "config.kafka.tls.max_version",
		WhatItDoes:   "Maximum TLS protocol version negotiated with Kafka brokers (default `1.3`).",
		Implications: "Pin `1.2` only when testing legacy broker compatibility or diagnosing TLS 1.3 cipher issues.",
		OptionNotes: map[string]string{
			"1.2": "Caps broker TLS negotiation at TLS 1.2.",
			"1.3": "Allows negotiation up to TLS 1.3.",
		},
	},
	{
		Path:         "config.kafka.tls.insecure_skip_verify",
		WhatItDoes:   "Skips server certificate hostname and trust verification for Kafka TLS connections.",
		Implications: "Unsafe for sensitive environments; prefer supplying `ca_cert_file` for internal CAs.",
	},
	{
		Path:         "config.kafka.tls.client_cert_file",
		WhatItDoes:   "PEM client certificate path or governed asset reference for Kafka mTLS authentication.",
		Implications: "Requires matching `config.kafka.tls.client_key_file`.",
	},
	{
		Path:         "config.kafka.tls.client_key_file",
		WhatItDoes:   "PEM private key path or governed asset reference for Kafka mTLS.",
		Implications: "Sensitive credential material; bind as a governed asset or project secret.",
	},
	{
		Path:         "config.kafka.tls.ca_cert_file",
		WhatItDoes:   "Custom PEM root CA bundle verifying Kafka broker TLS certificates.",
		Implications: "Required for brokers signed by private/enterprise Certificate Authorities.",
	},
	{
		Path:         "config.eventhubs.auth_type",
		WhatItDoes:   "Selects SAS connection string vs Azure Active Directory (`aad`) authentication for Event Hubs.",
		Implications: "When unset, uses `connection_string` / `connection_string_secret` if provided, falling back to Azure AD.",
		OptionNotes: map[string]string{
			"connection_string": "Authenticates using a Shared Access Signature Event Hubs connection string.",
			"aad":               "Authenticates using Azure Active Directory workload/managed identity or service principal credentials.",
		},
	},
	{
		Path:         "config.eventhubs.connection_string",
		WhatItDoes:   "Event Hubs SAS connection string or secret template (`{{secret.*}}`).",
		Implications: "Grant only Send or Listen claims appropriate to the test script's role; prefer `connection_string_secret`.",
	},
	{
		Path:         "config.eventhubs.connection_string_secret",
		WhatItDoes:   "Logical project secret name storing the Event Hubs SAS connection string.",
		Implications: "Safest way to keep SAS keys out of script definitions and archives.",
	},

	// --- errors_logging_diagnostics ---
	{
		Path:         "config.browser.traceparent",
		WhatItDoes:   "Injects W3C `traceparent` headers onto outbound browser network requests.",
		Implications: "Enables end-to-end RUM/APM correlation between real-browser interactions and backend Dynatrace/OTLP traces, assuming target CORS permits `traceparent`.",
	},
	{
		Path:         "config.browser.client_metrics",
		WhatItDoes:   "Collects Core Web Vitals (LCP, CLS, INP) and browser paint timings during real-browser runs.",
		Implications: "Incurs minimal observer overhead while enriching test reports with real front-end rendering percentiles.",
	},
	{
		Path:         "config.browser.capture_document_metrics",
		WhatItDoes:   "Records browser Navigation Timing milestones (DNS, TCP, TLS, TTFB, DOMContentLoaded, load) per page load.",
		Implications: "Essential for separating network/backend TTFB from client JS rendering bottlenecks.",
	},
	{
		Path:         "config.browser.capture_interactions",
		WhatItDoes:   "Records sanitized click/input gesture telemetry and target descriptor metadata on browser steps.",
		Implications: "Useful for debugging flaky UI actions during shakeout without logging sensitive form values.",
	},
	{
		Path:         "config.browser.experience_canary",
		WhatItDoes:   "Runs low-concurrency real-browser experience checks alongside high-scale HTTP load generation.",
		Implications: "Captures real UX degradation (layout shifts, broken hydration, SPAs stalling) caused by backend load.",
	},
	{
		Path:         "config.browser.ept_calibration",
		WhatItDoes:   "Appends `eptVisible=1` for Salesforce Lightning pages and captures Experienced Page Time (EPT) counters.",
		Implications: "Enable strictly when benchmarking Salesforce Lightning UI responsiveness.",
	},
	{
		Path:         "config.browser.har_capture",
		WhatItDoes:   "Controls when scrubbed HAR 1.2 network traces are saved for real-browser iterations (default `off`).",
		Implications: "Prefer `on_error` or `on_sla_breach` in sustained load tests to retain actionable evidence without filling generator disk space.",
		OptionNotes: map[string]string{
			"off":           "Never generates HAR archives during browser runs.",
			"on_error":      "Saves a scrubbed HAR archive only when an iteration or action fails.",
			"on_sla_breach": "Saves a scrubbed HAR archive when an action duration exceeds `har_sla_threshold_ms`.",
			"manual":        "Saves a HAR only when explicitly triggered by diagnostic actions/API.",
			"always":        "Saves a scrubbed HAR on every iteration (best reserved for short shakeouts).",
		},
	},
	{
		Path:         "config.browser.har_sla_threshold_ms",
		WhatItDoes:   "Duration threshold in milliseconds that triggers HAR capture when `har_capture` is `on_sla_breach`.",
		Implications: "Set just above your p95 browser step SLO to isolate slow-tail network waterfalls automatically.",
	},
	{
		Path:         "config.browser.har_artifact_dir",
		WhatItDoes:   "Directory path where standalone shakeout replays write temporary HAR working files.",
		Implications: "Author-visible script setting, but full managed runs always route HAR output to the controller's governed archive directory and block runtime overrides.",
	},
	{
		Path:         "config.browser.capture_screenshots",
		WhatItDoes:   "Controls automatic viewport screenshot capture in browser observers (default `on_error`).",
		Implications: "Explicit `browser_screenshot` steps still capture even when this policy is `off`.",
		OptionNotes: map[string]string{
			"off":        "Disables automatic screenshots even when actions fail.",
			"on_error":   "Captures a diagnostic screenshot automatically on action failures.",
			"per_action": "Captures a screenshot after every browser step (significant disk/time overhead; keep for short debugging runs).",
		},
	},
	{
		Path:         "config.eventhubs.observe_partition_tail",
		WhatItDoes:   "Periodically queries Event Hubs partition properties so consumer lag can be tracked alongside throughput.",
		Implications: "Adds periodic AMQP management calls controlled by `tail_poll_interval_ms`.",
	},
	{
		Path:         "config.eventhubs.tail_poll_interval_ms",
		WhatItDoes:   "Interval in milliseconds between Event Hubs partition-tail lag queries (default 10000 ms).",
		Implications: "Keep at 5000 ms or higher so management polling does not compete with consumer throughput.",
	},
	{
		Path:         "config.error_handling.fail_transaction_on_error_message",
		WhatItDoes:   "Marks enclosing business transactions failed whenever a `log` / script error message is emitted.",
		Implications: "Ensures soft application errors surfaced via custom error logging properly fail SLA transaction pass rates.",
	},
	{
		Path:         "config.error_handling.retry_on",
		WhatItDoes:   "Selects failure categories eligible for automatic retry when `max_retries > 0`.",
		Implications: "Avoid retrying non-idempotent POST/payment writes unless your API supports idempotency keys.",
		OptionNotes: map[string]string{
			"429":     "Retries HTTP 429 Too Many Requests responses.",
			"5xx":     "Retries transient HTTP 500–599 server error responses.",
			"timeout": "Retries actions that exceeded client read/request timeouts.",
			"network": "Retries low-level TCP/DNS/connection reset transport errors.",
		},
	},
	{
		Path:         "config.error_handling.retry_delay_ms",
		WhatItDoes:   "Base wait interval in milliseconds before performing the first action retry (default 1000 ms).",
		Implications: "Scaled on subsequent retries according to `retry_backoff` (`fixed`, `exponential`, or `retry_after`).",
	},
	{
		Path:         "config.error_handling.honor_retry_after",
		WhatItDoes:   "Honors server-returned `Retry-After` headers on HTTP 429 and 503 responses instead of solely using `retry_delay_ms`.",
		Implications: "Essential for realistic LLM/API backoff benchmarking against rate limiters; bounded by `retry_after_max_ms`.",
	},
	{
		Path:         "config.error_handling.retry_after_max_ms",
		WhatItDoes:   "Caps the maximum sleep honored from a server `Retry-After` header in milliseconds (0 uses 60000 ms / 60 s).",
		Implications: "Prevents a runaway `Retry-After: 86400` header from freezing VUsers past test stop timeouts.",
	},
	{
		Path:         "config.error_handling.snapshot_on_error",
		WhatItDoes:   "Retains sanitized request and response payload evidence whenever an action fails.",
		Implications: "Invaluable for diagnosing sporadic failures under load; respect `max_response_bytes` so memory stays bounded.",
	},
	{
		Path:         "config.results.property_analytics",
		WhatItDoes:   "Configures custom extracted properties promoted into structured run analytics aggregations.",
		Implications: "Keep cardinality bounded (avoid unique IDs like UUIDs or order numbers) to protect controller/Prometheus aggregation memory.",
	},
	{
		Path:         "config.results.csv_exports",
		WhatItDoes:   "Defines structured CSV result tables written into the test run archive.",
		Implications: "Ideal for exporting custom extracted telemetry rows without parsing full verbose logs.",
	},
	{
		Path:         "config.results.message_detail.sample_rate",
		WhatItDoes:   "Fraction (`0.0` to `1.0`) of HTTP-family exchanges recorded when `message_detail.mode` is `sampled` or `adaptive`.",
		Implications: "Use tiny rates (`0.001`–`0.01`) during high-TPS tests so capture caps (`max_items` / `max_total_bytes`) cover the full run window instead of filling in seconds.",
	},
	{
		Path:         "config.results.message_detail.include_resources",
		WhatItDoes:   "Includes embedded page resources (CSS, JS, images) inside message-detail archive captures.",
		Implications: "Usually disabled so capture slots remain focused on primary API/HTML documents.",
	},
	{
		Path:         "config.results.message_detail.max_items",
		WhatItDoes:   "Caps total retained message-detail exchange records per run (0 uses 128; maximum 4096).",
		Implications: "Balances post-test inspection breadth against archive disk footprint.",
	},
	{
		Path:         "config.results.message_detail.max_item_bytes",
		WhatItDoes:   "Caps payload bytes retained per captured HTTP exchange (0 uses 1048576 bytes, 1 MiB).",
		Implications: "Truncates oversized payloads gracefully rather than dropping important headers/metadata.",
	},
	{
		Path:         "config.results.message_detail.max_total_bytes",
		WhatItDoes:   "Aggregate byte ceiling across all retained message-detail captures in a run (0 uses 16777216 bytes, 16 MiB).",
		Implications: "Hard upper guardrail preventing multi-gigabyte debug dumps during heavy runs.",
	},
	{
		Path:         "config.results.protocol_mix.max_fallback_ratio",
		WhatItDoes:   "Maximum acceptable share (`0.0` to `1.0`, default `0.05`) of `auto`/`h3` HTTP requests falling back to TCP.",
		Implications: "Flags degraded UDP/QUIC reachability or Alt-Svc issues when exceeded once `min_samples` is met.",
	},
	{
		Path:         "config.results.protocol_mix.max_quic_failure_ratio",
		WhatItDoes:   "Maximum acceptable share (`0.0` to `1.0`, default `0.05`) of QUIC connection or request failures.",
		Implications: "Evaluated alongside `min_samples` to detect broken HTTP/3 edge/proxy deployments.",
	},
	{
		Path:         "config.results.protocol_mix.min_samples",
		WhatItDoes:   "Minimum eligible HTTP/3 requests required before evaluating protocol-mix fallback/failure thresholds (default 20).",
		Implications: "Prevents tiny smoke runs from triggering false protocol-mix warnings.",
	},
	{
		Path:         "config.observability.external_metrics",
		WhatItDoes:   "Lists external Prometheus or JSON metric endpoints polled as auxiliary telemetry during runs.",
		Implications: "Endpoints must comply with outbound SSRF/network policies; prefer governed monitoring integrations for infrastructure metrics.",
	},
	{
		Path:         "config.observability.trace_carrier",
		WhatItDoes:   "Controls W3C trace context header propagation across asynchronous messaging steps (`jms`, `kafka`, `eventhubs`).",
		Implications: "Setting `w3c` embeds `traceparent` headers inside message properties so downstream consumers link spans accurately.",
		OptionNotes: map[string]string{
			"":     "Uses default script/observability trace carrier behavior.",
			"none": "Disables inserting trace context headers into messaging records.",
			"w3c":  "Propagates W3C `traceparent` metadata into outbound messaging headers/properties.",
		},
	},
	{
		Path:         "config.log.on_error_only",
		WhatItDoes:   "Buffers extended/standard iteration logs in memory and flushes them only if an action in that iteration fails.",
		Implications: "Gives full debugging trace context around failures at scale without disk/console I/O overhead during healthy iterations.",
	},
	{
		Path:         "config.transaction_sla.default_threshold_ms",
		WhatItDoes:   "Sets the default per-sample response-time target (ms, excluding think time) for emitting transactions that do not define their own target.",
		Implications: "Errored transactions are excluded from pass/miss judging; can be overridden per scenario or group.",
	},
	{
		Path:         "config.transaction_sla.default_required_met_pct",
		WhatItDoes:   "Sets the default percentage of judged samples required to meet the response-time target (built-in default 95%).",
		Implications: "Overrides apply consistently across live monitoring snapshots, archive passes, and end-of-run verdicts.",
	},
	{
		Path:         "config.transaction_sla.transactions",
		WhatItDoes:   "Maps emitting transaction names to per-transaction `threshold_ms`, `required_met_pct`, or `disabled` opt-out overrides.",
		Implications: "Keys match case-insensitively and take precedence over group or script defaults; individual keys may be overridden at scenario or group scope.",
	},
	{
		Path:         "config.log.error_buffer_bytes",
		WhatItDoes:   "Per-VUser ring-buffer size in bytes used to retain iteration logs when `on_error_only` is enabled (0 uses 102400 bytes, 100 KiB).",
		Implications: "Multiply `error_buffer_bytes` by concurrent VUsers per generator pod when sizing pod memory limits.",
	},
	{
		Path:         "config.log.extended_options",
		WhatItDoes:   "Selects sub-categories emitted when `config.log.level` is `extended`.",
		Implications: "Enable only needed categories (such as `parameter_substitution`) to diagnose specific issues without drowning in verbose dumps.",
		OptionNotes: map[string]string{
			"parameter_substitution": "Logs resolved template expressions (`{{param.*}}`, `{{var.*}}`, `{{data.*}}`).",
			"data_returned":          "Logs truncated server response headers and bodies received during actions.",
			"advanced_trace":         "Logs low-level transport/protocol state transitions and internal diagnostics.",
		},
	},
	{
		Path:         "config.log.redact_run_evidence",
		WhatItDoes:   "Scrubs script-authored credential values from run logs, error snapshots, and debug archives.",
		Implications: "Enable for regulated environments or shared teams even when test scripts temporarily contain inline credentials.",
	},
}
