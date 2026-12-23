package dsl

// protocolConfigRichHelpEntries provides authored contextual help for
// protocol_behavior_session config catalog paths across HTTP, Web runtime,
// SOAP, WebSocket, gRPC, Java HTTP/VUser, Browser, Database, Network, Appium,
// SAP GUI, JMS, Kafka, and Event Hubs.
var protocolConfigRichHelpEntries = []ConfigFieldRichHelp{
	// --- HTTP & Web Runtime ---
	{
		Path:         "config.http.default_headers",
		WhatItDoes:   "Key/value map of default HTTP headers attached to every outbound request unless overridden on a step.",
		Implications: "Map keys follow Go header canonicalization; switch to `default_header_list` if header order, exact casing, or duplicate header names matter.",
	},
	{
		Path:         "config.http.default_header_list",
		WhatItDoes:   "Ordered array of default HTTP headers that preserves insertion order, exact letter casing, and duplicate keys.",
		Implications: "Ideal for strict WAFs or signature schemes sensitive to header order or casing.",
	},
	{
		Path:         "config.http.user_agent",
		WhatItDoes:   "Default `User-Agent` header sent on protocol-level HTTP requests when browser emulation is not overriding it.",
		Implications: "Unset sends no `User-Agent` header unless a request specifies one explicitly.",
	},
	{
		Path:         "config.http.accept_encoding",
		WhatItDoes:   "Default `Accept-Encoding` header advertised on HTTP requests (such as `gzip, deflate, br`).",
		Implications: "Unset omits `Accept-Encoding` unless manually authored or synthesized by browser emulation.",
	},
	{
		Path:         "config.http.accept_language",
		WhatItDoes:   "Default `Accept-Language` header advertised on HTTP requests.",
		Implications: "Useful for localized API/HTML benchmarks; unset omits the header unless browser emulation supplies it.",
	},
	{
		Path:         "config.http.max_meta_refresh",
		WhatItDoes:   "Maximum chained HTML `<meta http-equiv=\"refresh\">` redirects automatically followed after HTTP responses.",
		Implications: "Set > 0 only when mimicking browser meta-refresh SSO/interstitial hops at the protocol level; 0 ignores HTML meta-refresh tags.",
	},
	{
		Path:         "config.http.html_parse_mode",
		WhatItDoes:   "Filters which response `Content-Type` headers are scanned when `download_resources` / embedded resource discovery is enabled.",
		Implications: "Restricting to `html` avoids wasting CPU regex/HTML scans over large JSON or binary API payloads.",
		OptionNotes: map[string]string{
			"":     "Scans all content-bearing responses according to default resource parser rules.",
			"html": "Scans only `text/html` (and XHTML) document responses for embedded sub-resources.",
			"text": "Scans `text/*` responses in addition to HTML.",
			"any":  "Attempts resource discovery across any non-binary text-like response body.",
		},
	},
	{
		Path:         "config.http.cache_max_unused_iterations",
		WhatItDoes:   "Evicts per-VUser cached HTTP objects after they go unrequested for this many iterations (0 disables age eviction).",
		Implications: "Bounds long-running generator RAM on scripts cycling across huge URL sets while cache simulation is active.",
	},
	{
		Path:         "config.http.cache_excluded_mime_types",
		WhatItDoes:   "Response MIME prefixes or exact types that are never inserted into the per-VUser HTTP cache.",
		Implications: "Exclude dynamic `application/json` or streaming responses if origin `Cache-Control` headers are overly permissive.",
	},
	{
		Path:         "config.http.html_excluded_mime_types",
		WhatItDoes:   "Response MIME types skipped when scanning for embedded HTML scripts, stylesheets, or images.",
		Implications: "Reduces parser overhead on responses mislabeled or uninteresting for sub-resource extraction.",
	},
	{
		Path:         "config.http.http_errors_as_warnings",
		WhatItDoes:   "Records HTTP 4xx and 5xx responses as warnings instead of marking the executed action failed.",
		Implications: "Enable sparingly (e.g., reproducing legacy LoadRunner behavior); keeping it false gives accurate error-rate SLAs unless explicit status checks allow 4xx.",
	},
	{
		Path:         "config.http.fail_noncritical_resources",
		WhatItDoes:   "Controls whether failed non-document embedded resources (CSS/JS/image sub-fetches) fail the parent page step.",
		Implications: "Unset logs sub-resource failures as warnings while still failing if a primary document/frame fetch fails.",
	},
	{
		Path:         "config.http.resource_timeout_as_warning",
		WhatItDoes:   "Downgrades timeouts on embedded sub-resource downloads to warnings rather than failing the parent page step.",
		Implications: "Unset inherits the parent resource failure policy; `false` fails the step whenever any sub-resource times out.",
	},
	{
		Path:         "config.http.legacy_html_checks",
		WhatItDoes:   "Controls evaluation of imported LoadRunner `web_find` HTML text assertions (default enabled).",
		Implications: "Disable only if intentionally migrating away from legacy global HTML checks toward explicit per-step `assertions` / `content_checks`.",
	},
	{
		Path:         "config.http.content_check_error_limit",
		WhatItDoes:   "Caps how many content-check failure diagnostics are emitted per response (0 uses the default limit).",
		Implications: "Protects logs when sweeping response rules hit repeated matches inside large pages.",
	},
	{
		Path:         "config.http.aura_recorded_failures",
		WhatItDoes:   "Defines how `aura_actions_success` checks treat Salesforce Aura sub-actions that already returned failures during the original recording.",
		Implications: "Keeping `require_success` catches unexpected sub-action errors; switch to `accept_recorded` when baseline recordings intentionally exercised noisy background Aura widgets.",
		OptionNotes: map[string]string{
			"require_success": "Requires all Salesforce Aura sub-actions in the response to succeed.",
			"accept_recorded": "Tolerates sub-action failures that also failed in the recorded baseline response.",
		},
	},
	{
		Path:         "config.http.traceparent",
		WhatItDoes:   "Injects W3C `traceparent` distributed tracing headers onto outbound HTTP requests (default enabled).",
		Implications: "Allows downstream services, Dynatrace, and OTLP collectors to link load generator steps to server traces.",
	},
	{
		Path:         "config.http.traceparent_sampled",
		WhatItDoes:   "Sets the `sampled` flag (`01` vs `00`) on synthesized W3C `traceparent` headers (default enabled).",
		Implications: "Leave enabled during smoke/APM diagnostics; disable if high-rate load tests would trigger unwanted tail-sampling pressure on upstream tracers.",
	},
	{
		Path:         "config.web_runtime.additional_attributes",
		WhatItDoes:   "Key/value runtime attributes preserved as provenance evidence from imported VuGen/LoadRunner scripts.",
		Implications: "Informational only — the APEX Load engine does not read these raw keys at runtime.",
	},
	{
		Path:         "config.web_runtime.download_filters.mode",
		WhatItDoes:   "Controls embedded sub-resource host filtering when `download_resources` fetches page dependencies.",
		Implications: "Very helpful for blocking third-party ad/analytics hosts (`block_list`) or keeping load focused strictly on in-scope domains (`allow_list`).",
		OptionNotes: map[string]string{
			"":           "Disables custom host filtering.",
			"none":       "Explicitly downloads sub-resources from all discovered hosts.",
			"allow_list": "Downloads sub-resources only from hosts listed in `download_filters.hosts`.",
			"block_list": "Downloads sub-resources from all hosts except those matching `download_filters.hosts`.",
		},
	},
	{
		Path:         "config.web_runtime.download_filters.hosts",
		WhatItDoes:   "Hostnames or wildcard host patterns evaluated according to `download_filters.mode`.",
		Implications: "Pair with `allow_list` to exclude CDNs/third-party trackers from polluting application test metrics.",
	},
	{
		Path:         "config.web_runtime.content_checks",
		WhatItDoes:   "Global response validation rules checked automatically across HTTP responses.",
		Implications: "Acts similarly to LoadRunner global content checks (`web_global_verification`); catch custom error banners returned with HTTP 200.",
	},
	{
		Path:         "config.web_runtime.network_simulation.mode",
		WhatItDoes:   "Selects bandwidth throttling and WAN latency shaping applied to simulated VUser HTTP traffic.",
		Implications: "Simulating mobile/3G profiles increases active connection hold time and memory per VUser accordingly.",
		OptionNotes: map[string]string{
			"":       "Runs at unthrottled generator network speed.",
			"max":    "Disables bandwidth throttling and added network delay.",
			"preset": "Applies a named link profile from `network_simulation.preset`.",
			"custom": "Applies explicit `bandwidth_kbps`, `download_kbps`, `upload_kbps`, `latency_ms`, `jitter_ms`, and `packet_loss_pct` values.",
		},
	},
	{
		Path:         "config.web_runtime.network_simulation.preset",
		WhatItDoes:   "Selects a standard WAN link profile when `network_simulation.mode` is `preset`.",
		Implications: "Models constrained customer branches or cellular links without tuning kbps/latency individually.",
		OptionNotes: map[string]string{
			"":          "No preset selected.",
			"56k":       "Simulated 56 kbps dial-up/narrowband profile.",
			"dsl":       "Simulated residential DSL link speed and latency.",
			"t1":        "Simulated 1.544 Mbps T1 WAN circuit.",
			"10mbps":    "Simulated 10 Mbps broadband/Ethernet link.",
			"3g":        "Simulated 3G cellular link: 1.6 Mbps down, 768 kbps up, 150 ms latency.",
			"4g":        "Simulated 4G cellular link: 9 Mbps each way, 85 ms latency.",
			"lte":       "Simulated LTE cellular link: 12 Mbps each way, 35 ms latency.",
			"5g_sub6":   "Simulated 5G sub-6 GHz link: 100 Mbps down, 20 Mbps up, 20 ms latency.",
			"5g_mmwave": "Simulated 5G millimetre-wave link: 1 Gbps down, 50 Mbps up, 10 ms latency.",
			"fiber":     "Simulated fiber broadband: 1 Gbps each way, 2 ms latency.",
		},
	},
	{
		Path:         "config.web_runtime.network_simulation.bandwidth_kbps",
		WhatItDoes:   "Bandwidth cap in kilobits per second for both directions when `network_simulation.mode` is `custom`.",
		Implications: "0 imposes no bandwidth cap. The cap applies to each connection, so a VUser with several open connections can move more in total. `download_kbps` and `upload_kbps` each win over it for their own direction.",
	},
	{
		Path:         "config.web_runtime.network_simulation.download_kbps",
		WhatItDoes:   "Download (response) bandwidth cap in kilobits per second under custom network simulation; on browsers it also overrides a preset's download rate.",
		Implications: "0 falls back to `bandwidth_kbps`. Applies to each connection. Mobile links usually download faster than they upload.",
	},
	{
		Path:         "config.web_runtime.network_simulation.upload_kbps",
		WhatItDoes:   "Upload (request) bandwidth cap in kilobits per second under custom network simulation; on browsers it also overrides a preset's upload rate.",
		Implications: "0 falls back to `bandwidth_kbps`. Applies to each connection; large request bodies and file uploads feel it most.",
	},
	{
		Path:         "config.web_runtime.network_simulation.latency_ms",
		WhatItDoes:   "Injected artificial network delay in milliseconds under custom network simulation. HTTP adds it once on the request and once on the response, so a request waits about twice the value; a browser adds it once per request (Chromium's minimum request latency).",
		Implications: "Impacts connection establishment and serial sub-resource waterfalls proportionally.",
	},
	{
		Path:         "config.web_runtime.network_simulation.jitter_ms",
		WhatItDoes:   "Random latency variance in milliseconds added on top of `latency_ms`.",
		Implications: "Models noisy cellular/WAN links rather than uniform delay.",
	},
	{
		Path:         "config.web_runtime.network_simulation.packet_loss_pct",
		WhatItDoes:   "Simulated packet drop probability (`0`–`100%`) for WAN impairment testing.",
		Implications: "Even small packet loss percentages sharply degrade HTTP throughput due to retransmission delays.",
	},
	{
		Path:         "config.web_runtime.streaming.mode",
		WhatItDoes:   "Selects media streaming playback and bitrate adaptation emulation for HLS/DASH video scenarios.",
		Implications: "Used primarily on imported LoadRunner multimedia streaming scripts.",
		OptionNotes: map[string]string{
			"":         "Disables streaming buffer simulation.",
			"adaptive": "Adjusts segment bitrate dynamically using `bandwidth_estimation`.",
			"fixed":    "Fetches segments targeting `fixed_bitrate_kbps`.",
		},
	},
	{
		Path:         "config.web_runtime.streaming.bandwidth_estimation",
		WhatItDoes:   "Algorithm used to estimate available throughput in `adaptive` streaming mode (default `rolling`).",
		Implications: "`rolling` smooths bitrate switches over recent segments; `instant` reacts immediately to segment fetch swings.",
		OptionNotes: map[string]string{
			"":        "Defaults to rolling throughput smoothing.",
			"rolling": "Smooths observed segment bandwidth across multiple downloads.",
			"instant": "Bases next bitrate decision directly on the last segment download rate.",
		},
	},
	{
		Path:         "config.web_runtime.streaming.buffer_size_seconds",
		WhatItDoes:   "Target playback buffer depth in seconds maintained during streaming emulation.",
		Implications: "Controls ahead-of-playhead segment prefetch pacing.",
	},
	{
		Path:         "config.web_runtime.streaming.fixed_bitrate_kbps",
		WhatItDoes:   "Target media stream bitrate in kbps when `streaming.mode` is `fixed`.",
		Implications: "Ignored in `adaptive` mode.",
	},
	{
		Path:         "config.web_runtime.data_formatting.auto_detect",
		WhatItDoes:   "Automatically applies detected Data Format Extensions (DFEs) to encode/decode structured HTTP parameters.",
		Implications: "Preserved from LoadRunner DFE imports for payload decoding fidelity.",
	},
	{
		Path:         "config.web_runtime.data_formatting.chain",
		WhatItDoes:   "Ordered list of Data Format Extension transforms applied to outbound or inbound payloads.",
		Implications: "Transforms execute in declared array order (for example URL-encode after Base64).",
	},
	{
		Path:         "config.web_runtime.source_ips",
		WhatItDoes:   "List of local NIC source IP addresses bound round-robin/per-VUser for multi-IP load generation.",
		Implications: "All listed IPs must actually be configured on the generator host/pod interface or dialing will fail.",
	},
	{
		Path:         "config.web_runtime.network_profiles",
		WhatItDoes:   "Weighted list of network impairment profiles assigned randomly across VUsers.",
		Implications: "Lets a single run mix fast office users and slower mobile users proportionally.",
	},

	// --- SOAP, WebSocket, gRPC ---
	{
		Path:         "config.soap.version",
		WhatItDoes:   "Default SOAP envelope specification (`1.1` or `1.2`, default `1.1`).",
		Implications: "Governs generated `Envelope` XML namespaces (`schemas.xmlsoap.org` vs `w3.org/2003/05`), `SOAPAction` vs `Content-Type` action parameters, and fault parsing.",
		OptionNotes: map[string]string{
			"1.1": "SOAP 1.1 (`text/xml` and explicit `SOAPAction` header).",
			"1.2": "SOAP 1.2 (`application/soap+xml` with `action` media-type parameter).",
		},
	},
	{
		Path:         "config.soap.namespaces",
		WhatItDoes:   "Prefix-to-URI XML namespace declarations injected onto generated SOAP envelopes (`body_mode: generated`).",
		Implications: "Raw XML bodies (`body_mode: raw`) transmit verbatim and do not merge these declarations automatically.",
	},
	{
		Path:         "config.soap.fault_handling.fail_on_fault",
		WhatItDoes:   "Marks the SOAP step failed whenever the response XML contains a `<Fault>` element, even on HTTP 200.",
		Implications: "Many SOAP services return application errors inside HTTP 200/500 SOAP Faults; enable to catch business-layer SOAP failures reliably.",
	},
	{
		Path:         "config.websocket.callback_interval_ms",
		WhatItDoes:   "Polling interval in milliseconds when inspecting asynchronous WebSocket push frames (1–60000 ms; default 500 ms).",
		Implications: "Shorter intervals catch push events faster during interactive assertions at slightly higher goroutine wakeups.",
	},
	{
		Path:         "config.websocket.subprotocol",
		WhatItDoes:   "Negotiated `Sec-WebSocket-Protocol` value requested during WebSocket handshake.",
		Implications: "Must match a subprotocol supported by the gateway (for example `graphql-ws` or `stomp`).",
	},
	{
		Path:         "config.grpc.proto_files",
		WhatItDoes:   "Compiled protobuf FileDescriptorSet (`.pb`/`.binpb`) files loaded at start so gRPC methods resolve without server reflection.",
		Implications: "Recommended for production-hardened clusters where gRPC Server Reflection is disabled.",
	},
	{
		Path:         "config.grpc.use_reflection",
		WhatItDoes:   "Dynamically discovers gRPC service and message schemas at runtime via gRPC Server Reflection (default disabled).",
		Implications: "Convenient for dev/staging endpoints when compiled descriptors aren't bundled; adds initial reflection RPC overhead.",
	},
	{
		Path:         "config.grpc.metadata",
		WhatItDoes:   "Default HTTP/2 gRPC metadata key/value headers attached to every outbound RPC.",
		Implications: "Use for tenant IDs, API keys, or custom correlation metadata shared across RPC steps.",
	},

	// --- Java HTTP & Java VUser ---
	{
		Path:         "config.java_http.codec",
		WhatItDoes:   "Serialization codec used for `java_http` request/response payloads (default `java_serialized_object_base64`).",
		Implications: "Current bounded `java_http` runtime executes base64 Java serialized object envelopes only.",
		OptionNotes: map[string]string{
			"java_serialized_object_base64": "Transmits base64-decoded/re-encoded Java serialized object streams inside HTTP bodies.",
		},
	},
	{
		Path:         "config.java_http.helper_mode",
		WhatItDoes:   "Selects how Java object payloads are handled (only `embedded` is implemented).",
		Implications: "External sidecar helper execution is reserved for `java_vuser`, not `java_http`.",
		OptionNotes: map[string]string{
			"":         "Resolves to the default `embedded` bounded codec.",
			"embedded": "Executes the built-in Go bounded Java serialization codec directly inside generators.",
		},
	},
	{
		Path:         "config.java_http.body_encoding",
		WhatItDoes:   "Declares the wire/authored encoding of `java_http` request bodies (fixed to `base64`).",
		Implications: "Ensures binary Java serialized frames survive JSON script storage cleanly.",
		OptionNotes: map[string]string{
			"base64": "Decodes authored base64 request payloads to raw binary bytes on the wire.",
		},
	},
	{
		Path:         "config.java_http.content_type",
		WhatItDoes:   "Default `Content-Type` header sent on `java_http` requests (default `application/x-java-serialized-object`).",
		Implications: "Match whatever servlet content type header your Spring/GWT/RMI endpoint expects.",
	},
	{
		Path:         "config.java_http.accept",
		WhatItDoes:   "Default `Accept` header transmitted on `java_http` HTTP requests.",
		Implications: "Leave unset unless the server performs content-type negotiation via `Accept`.",
	},
	{
		Path:         "config.java_http.object_schema",
		WhatItDoes:   "Imported root Java class/schema hint (not supported by embedded `java_http`; validation rejects non-empty values).",
		Implications: "Retained strictly so imported drafts can be inspected and cleared cleanly.",
	},
	{
		Path:         "config.java_http.request_mapping",
		WhatItDoes:   "Imported field-to-serialized-property map (not supported by embedded `java_http`; must be cleared before execution).",
		Implications: "Validation blocks running scripts with non-empty `request_mapping`; parameterize base64/text fields directly or use `java_vuser`.",
	},
	{
		Path:         "config.java_http.response_mapping",
		WhatItDoes:   "Maps output variable names to regular expressions evaluated over the raw `java_http` response body.",
		Implications: "First regex capture group (or full match) is stored in `{{var.<name>}}` for subsequent actions.",
	},
	{
		Path:         "config.java_http.extractor_type",
		WhatItDoes:   "Imported default extractor selector for `java_http` (unsupported at runtime; must remain cleared).",
		Implications: "Use `response_mapping` or per-step extractors instead.",
	},
	{
		Path:         "config.java_http.preserve_binary_result",
		WhatItDoes:   "Retains base64-encoded binary response payloads inside error/diagnostic snapshots.",
		Implications: "Useful when debugging deserialization errors on raw Java streams; keep off at scale to save memory.",
	},
	{
		Path:         "config.java_vuser.enabled",
		WhatItDoes:   "Author-visible toggle matching the operator runner flag (`APEXLOAD_JAVA_VUSER_RUNNER_ENABLED`).",
		Implications: "Replay obeys only the external Java runner container's operator configuration; setting this in script JSON alone does not unlock `java_vuser` execution.",
	},
	{
		Path:         "config.java_vuser.runner_command",
		WhatItDoes:   "Operator-governed Java launcher binary path (`APEXLOAD_JAVA_VUSER_*`).",
		Implications: "Read-only in replay: script JSON documents imported intent without letting scripts execute arbitrary host binaries.",
	},
	{
		Path:         "config.java_vuser.harness_jar",
		WhatItDoes:   "Operator-governed path to the APEX Load Java VUser harness JAR (`APEXLOAD_JAVA_VUSER_*`).",
		Implications: "Read-only in replay; pinned on the runner container for containment.",
	},
	{
		Path:         "config.java_vuser.classpath",
		WhatItDoes:   "Ordered list of JAR or class directory entries passed onto the Java VUser JVM classpath.",
		Implications: "Governed by `javarunner` path validation; prefer uploaded `classpath_assets` for distributed Kubernetes runners.",
	},
	{
		Path:         "config.java_vuser.classpath_assets",
		WhatItDoes:   "Content-addressed governed JAR assets bound into the Java VUser runner container.",
		Implications: "Recommended for portable multi-generator execution without baking JARs into container images.",
	},
	{
		Path:         "config.java_vuser.work_dir",
		WhatItDoes:   "Operator-configured working directory for Java VUser runner subprocesses (`APEXLOAD_JAVA_VUSER_*`).",
		Implications: "Controlled strictly by runner policy; replay ignores untrusted script overrides.",
	},
	{
		Path:         "config.java_vuser.jdk_selection",
		WhatItDoes:   "Chooses between the runner container's built-in JDK and an operator-specified `jdk_home` (default `internal`).",
		Implications: "Custom `specified` paths must be permitted by runner policy.",
		OptionNotes: map[string]string{
			"internal":  "Uses the default JDK shipped inside the external Java VUser runner container.",
			"specified": "Uses the JDK installation located at `config.java_vuser.jdk_home`.",
		},
	},
	{
		Path:         "config.java_vuser.jdk_home",
		WhatItDoes:   "JDK home directory used when `jdk_selection` is `specified`.",
		Implications: "Subject to external-runner allowlisting.",
	},
	{
		Path:         "config.java_vuser.additional_vm_parameters",
		WhatItDoes:   "Governed JVM flags (`-X*`, `-D*`) appended to the Java VUser child JVM command line.",
		Implications: "Filtered strictly by `javarunner` security policy; arbitrary agent/library injection flags are rejected.",
	},
	{
		Path:         "config.java_vuser.use_xbootclasspath",
		WhatItDoes:   "Prepends/appends classpath entries via `-Xbootclasspath/a` for legacy Java integrations.",
		Implications: "Use only when required by old JDK/boot libraries.",
	},
	{
		Path:         "config.java_vuser.dedicated_class_loader",
		WhatItDoes:   "Creates an isolated `ClassLoader` per VUser when sharing a JVM process.",
		Implications: "Helps isolate static singletons across VUsers at higher class metadata footprint.",
	},
	{
		Path:         "config.java_vuser.skip_parameter_evaluation",
		WhatItDoes:   "Skips automatic `lr_parameters` snapshot injection before invoking each Java VUser method.",
		Implications: "Micro-optimization if scripts pass values explicitly and do not rely on runtime parameter substitution inside Java code.",
	},
	{
		Path:         "config.java_vuser.param_left_brace",
		WhatItDoes:   "Opening parameter delimiter expected by `lr.eval_string` (default `{`).",
		Implications: "Match LoadRunner Java script delimiter settings if your Java source escapes curly braces in JSON payloads.",
	},
	{
		Path:         "config.java_vuser.param_right_brace",
		WhatItDoes:   "Closing parameter delimiter expected by `lr.eval_string` (default `}`).",
		Implications: "Must pair cleanly with `param_left_brace`.",
	},

	// --- Database, Network, Appium, SAP GUI ---
	{
		Path:         "config.database.max_rows",
		WhatItDoes:   "Caps rows materialized per `db_query` result set (unset uses 100; maximum 1000).",
		Implications: "Protects VUser heap when diagnostic or test SELECT statements match wide tables.",
	},
	{
		Path:         "config.database.read_only",
		WhatItDoes:   "Opens SQL transactions in read-only mode to block unintended writes.",
		Implications: "Recommended safeguard when load testing analytics replicas or shared read databases.",
	},
	{
		Path:         "config.database.rollback_on_teardown",
		WhatItDoes:   "Rolls back any still-open SQL transaction when the VUser stops (teardown), not at the end of each iteration.",
		Implications: "A transaction left open by a failed iteration stays open into the next iteration, where `db_begin` fails while it is active; commit or roll back (`db_commit` / `db_rollback`) within the same iteration.",
	},
	{
		Path:         "config.network.from",
		WhatItDoes:   "Default SMTP `MAIL FROM` sender address for network email steps.",
		Implications: "Config fields resolve only `{{secret.NAME}}` (and `{{env.KEY}}` from an environment override); for a per-VUser sender, set the step's `params.from`, which is template-expanded per action.",
	},
	{
		Path:         "config.network.to",
		WhatItDoes:   "Default SMTP `RCPT TO` recipient address list.",
		Implications: "Point test mail toward a sink/sinkhole domain so load runs never spam external mailboxes.",
	},
	{
		Path:         "config.network.base_dn",
		WhatItDoes:   "Default LDAP base Distinguished Name (for example `dc=example,dc=com`) for directory searches.",
		Implications: "Overridable on individual LDAP actions.",
	},
	{
		Path:         "config.appium.capabilities",
		WhatItDoes:   "W3C / Appium capability map identifying platformName, deviceName, automationName, and app bundle/activity.",
		Implications: "Must match an available connected device or emulator on `config.appium.server_url`.",
	},
	{
		Path:         "config.sapgui.session_behavior",
		WhatItDoes:   "Records how imported SAP GUI runs attach to or open SAP GUI sessions (default `reuse`).",
		Implications: "Informational/import setting (`sap_gui` runtime execution is not currently bundled).",
		OptionNotes: map[string]string{
			"reuse":       "Reuses an existing logged-in SAP session across iterations.",
			"attach":      "Attaches to an already-open SAP GUI session window.",
			"new_session": "Spawns a fresh SAP GUI session window per run/iteration.",
		},
	},
	{
		Path:         "config.sapgui.auto_logon",
		WhatItDoes:   "Controls whether SAP GUI automatically runs logon with configured client/username/password before steps.",
		Implications: "Preserved for imported SAP script parity review.",
	},

	// --- Browser & Browser Emulation ---
	{
		Path:         "config.browser.headless",
		WhatItDoes:   "Runs Playwright Chromium headlessly without a visible desktop window (default enabled).",
		Implications: "Always leave enabled on Kubernetes/Linux generators without an X11 display; turn off only for local workstation visual debugging.",
	},
	{
		Path:         "config.browser.slow_mo_ms",
		WhatItDoes:   "Adds an artificial pause in milliseconds before every Playwright DOM action (0 disables).",
		Implications: "Handy during local headed troubleshooting; keep `0` for accurate latency measurements.",
	},
	{
		Path:         "config.browser.cache_enabled",
		WhatItDoes:   "Permits Chromium's browser HTTP disk/memory cache across navigations (default enabled).",
		Implications: "Simulates realistic repeat navigation caching unless testing strictly cold cache loads (`new_user_per_iteration` or cache disabled).",
	},
	{
		Path:         "config.browser.cache_content_urls",
		WhatItDoes:   "Allows Chromium cache policy emulation settings for HTML content documents in addition to static assets.",
		Implications: "Kept aligned with `browser_emulation.cache.cache_content_urls`.",
	},
	{
		Path:         "config.browser.check_newer_versions",
		WhatItDoes:   "Forces conditional HTTP revalidation (`If-None-Match` / `If-Modified-Since`) on cached page visits.",
		Implications: "Models browser reload behavior rather than pure back/forward cache hits.",
	},
	{
		Path:         "config.browser.new_user_per_iteration",
		WhatItDoes:   "Clears browser cookies, storage, and cache at each iteration boundary to simulate brand-new visitors.",
		Implications: "Increases initial asset transfer and login overhead compared with warm returning-user sessions.",
	},
	{
		Path:         "config.browser_emulation.browser_type",
		WhatItDoes:   "Selects the emulated browser family (`chrome`, `edge`, `firefox`, `safari`, or `ie`) when `browser_emulation.mode` is `specific`.",
		Implications: "Synthesizes realistic header sets and cache semantics for protocol-level HTTP VUsers.",
		OptionNotes: map[string]string{
			"chrome":  "Google Chrome browser emulation profile.",
			"edge":    "Microsoft Edge Chromium emulation profile.",
			"firefox": "Mozilla Firefox browser emulation profile.",
			"safari":  "Apple Safari WebKit emulation profile.",
			"ie":      "Legacy Internet Explorer profile for imported scripts.",
		},
	},
	{
		Path:         "config.browser_emulation.browser_version",
		WhatItDoes:   "Specific browser version string paired with `browser_emulation.browser_type`.",
		Implications: "Controls version tokens inside the synthesized `User-Agent` and client hints headers.",
	},
	{
		Path:         "config.browser_emulation.platform",
		WhatItDoes:   "Target OS platform paired with `browser_emulation.browser_type` for `User-Agent` synthesis.",
		Implications: "Choose mobile vs desktop platforms carefully when edge CDNs route responsive HTML differently.",
		OptionNotes: map[string]string{
			"windows": "Desktop Windows platform token.",
			"macos":   "Desktop macOS platform token.",
			"linux":   "Desktop Linux platform token.",
			"android": "Mobile Android platform token.",
			"ios":     "Mobile iOS platform token.",
		},
	},
	{
		Path:         "config.browser_emulation.language",
		WhatItDoes:   "Emulated `Accept-Language` value emitted during `browser_emulation` HTTP requests.",
		Implications: "Explicit `config.http.accept_language` can override if specified per step/header.",
	},
	{
		Path:         "config.browser_emulation.custom_user_agent",
		WhatItDoes:   "Verbatim `User-Agent` header transmitted when `browser_emulation.mode` is `custom`.",
		Implications: "Allows exact parity with proprietary mobile apps or synthetic monitoring beacons.",
	},
	{
		Path:         "config.browser_emulation.cache.clear_cache_for_new_user",
		WhatItDoes:   "Flushes the per-VUser HTTP cache when `new_user_each_iteration` creates a new simulated user session (default enabled).",
		Implications: "Keep enabled for realistic cold-start first-page benchmarks.",
	},
	{
		Path:         "config.browser_emulation.cache.simulate_cache",
		WhatItDoes:   "Enables RFC HTTP response cache simulation (`Cache-Control`, `Expires`, `ETag`) in protocol-level HTTP VUsers.",
		Implications: "Significantly changes backend static-asset hits across multi-step journeys compared with downloading every CSS/JS file on every view.",
	},
	{
		Path:         "config.browser_emulation.cache.cache_content_urls",
		WhatItDoes:   "Permits caching HTML document responses in addition to static CSS/JS/image sub-resources.",
		Implications: "Useful if testing CDN-cached HTML storefronts; disable when pages carry user-specific state.",
	},
	{
		Path:         "config.browser_emulation.cache.check_newer_versions",
		WhatItDoes:   "Sends conditional `If-Modified-Since` / `If-None-Match` validation even for unexpired cached resources.",
		Implications: "Increases 304 Not Modified request traffic on the origin/CDN.",
	},
	{
		Path:         "config.browser_emulation.cache.download_non_html_resources",
		WhatItDoes:   "Parses HTML responses and automatically fetches referenced stylesheets, scripts, and images concurrently.",
		Implications: "Multiplies HTTP requests per page step; disable for pure REST/API scripts.",
	},
	{
		Path:         "config.browser_emulation.cache.new_user_each_iteration",
		WhatItDoes:   "Resets simulated cookies, TLS sessions, and cache (when `clear_cache_for_new_user` is true) at each iteration start.",
		Implications: "Models distinct new customers each iteration instead of long-lived returning visitors.",
	},
	{
		Path:         "config.browser_emulation.cache.simulate_prefetch",
		WhatItDoes:   "Also requests `<link rel=\"prefetch|preload|prerender\">` resource hints found in HTML pages.",
		Implications: "Adds speculative background resource traffic matching modern Chrome/Edge navigation behavior.",
	},

	// --- JMS ---
	{
		Path:         "config.jms.destination_type",
		WhatItDoes:   "Selects point-to-point `queue` vs pub/sub `topic` semantics for JMS destinations (default `queue`).",
		Implications: "Individual JMS steps can override destination type if a script mixes queues and topics.",
		OptionNotes: map[string]string{
			"queue": "Point-to-point JMS queue delivery.",
			"topic": "Publish/subscribe JMS topic delivery (use `subscription` for durable topic reads).",
		},
	},
	{
		Path:         "config.jms.acknowledgement",
		WhatItDoes:   "JMS message acknowledgement mode (`auto` default).",
		Implications: "Note that `client` and `transacted` acknowledgement modes execute only in `config.jms.mock: true` mode.",
		OptionNotes: map[string]string{
			"auto":       "Session automatically acknowledges delivered messages.",
			"dups_ok":    "Lazy acknowledgement permitting redelivery on crash for slightly higher throughput.",
			"client":     "Explicit client acknowledgement (mock broker mode only).",
			"transacted": "Local JMS transacted session commit/rollback (mock broker mode only).",
		},
	},
	{
		Path:         "config.jms.delivery_mode",
		WhatItDoes:   "Sets whether produced JMS messages require durable broker persistence (`persistent` default).",
		Implications: "`non_persistent` throughput is much higher because brokers skip synchronous disk writes, while `persistent` tests durable SLA latency.",
		OptionNotes: map[string]string{
			"persistent":     "Marks messages persistent/durable so the broker writes them to stable storage.",
			"non_persistent": "Marks messages transient/non-durable for minimum broker latency.",
		},
	},
	{
		Path:         "config.jms.subscription",
		WhatItDoes:   "Durable or shared topic subscription name used when consuming from a JMS topic.",
		Implications: "Ensure unique per-VUser or shared subscription names depending on whether each VUser should receive a full broadcast copy or compete on a shared queue.",
	},
	{
		Path:         "config.jms.reply_to",
		WhatItDoes:   "Default `ReplyTo` queue or topic set on JMS request-reply messages.",
		Implications: "Consumers correlate responses using `JMSCorrelationID` against this destination.",
	},
	{
		Path:         "config.jms.properties",
		WhatItDoes:   "Custom key/value JMS connection and broker properties passed to the underlying adapter.",
		Implications: "For example, `adapter=sidecar` routes Solace JMS through the external sidecar runner instead of built-in AMQP.",
	},
	{
		Path:         "config.jms.mock",
		WhatItDoes:   "Runs JMS actions against the local in-memory mock broker instead of dialing an external network broker.",
		Implications: "Great for offline CI shakeouts and script logic tests; always disable for real infrastructure load tests.",
	},

	// --- Kafka ---
	{
		Path:         "config.kafka.profile",
		WhatItDoes:   "Optional protocol compatibility preset for specialized Kafka surfaces (such as Azure Event Hubs Kafka endpoint).",
		Implications: "Choosing `eventhubs` enables Event Hubs limits (such as 1 MiB max message cap) and Azure AD defaults cleanly.",
		OptionNotes: map[string]string{
			"":          "Standard Apache Kafka broker behavior.",
			"eventhubs": "Azure Event Hubs Kafka-protocol endpoint compatibility profile.",
		},
	},
	{
		Path:         "config.kafka.consumer_group",
		WhatItDoes:   "Consumer group ID used by `kafka_consume` steps to track committed offsets and share partitions.",
		Implications: "VUsers sharing one `consumer_group` rebalance partitions across the group; distinct IDs let each VUser read independently.",
	},
	{
		Path:         "config.kafka.auto_offset_reset",
		WhatItDoes:   "Starting partition offset when a `consumer_group` has no committed offset (`latest` default).",
		Implications: "Switch to `earliest` in smoke tests that produce seed events before launching consumers.",
		OptionNotes: map[string]string{
			"earliest": "Begins reading from the oldest available record in each partition.",
			"latest":   "Waits at the tail and reads only records produced after the consumer joins.",
		},
	},
	{
		Path:         "config.kafka.isolation_level",
		WhatItDoes:   "Determines whether Kafka consumers return uncommitted/aborted transactional records.",
		Implications: "Pair `read_committed` with transactional producers when verifying exactly-once end-to-end pipelines.",
		OptionNotes: map[string]string{
			"":                 "Uses broker/client default (`read_uncommitted`).",
			"read_uncommitted": "Delivers all records immediately in offset order, including open/aborted transactions.",
			"read_committed":   "Blocks past open transactions and filters out aborted transactional records.",
		},
	},
	{
		Path:         "config.kafka.consumer_transactions",
		WhatItDoes:   "Enables atomic consume-process-produce offset commits within Kafka transactions.",
		Implications: "Requires a valid `transactional_id` and broker transaction coordinator support.",
	},
	{
		Path:         "config.kafka.acks",
		WhatItDoes:   "Broker acknowledgement level required before `kafka_produce` reports success (default `all`).",
		Implications: "Stronger acks (`all`) increase tail latency and ensure zero data loss across ISR replicas; `none` or `leader` maximizes raw publish TPS.",
		OptionNotes: map[string]string{
			"none":   "Fire-and-forget (`acks=0`): returns immediately after socket write without waiting for broker ack.",
			"leader": "Waits for partition leader write acknowledgement (`acks=1`).",
			"all":    "Waits for all in-sync replicas (`acks=-1` / `all`) for maximum durability.",
		},
	},
	{
		Path:         "config.kafka.idempotence",
		WhatItDoes:   "Toggles Kafka idempotent producer sequence tracking to prevent duplicate writes across retries.",
		Implications: "Enabled automatically by modern Kafka clients when compatible; turn `disabled` only for brokers disallowing idempotent PIDs or when measuring raw non-idempotent `acks=1`.",
		OptionNotes: map[string]string{
			"":         "Uses the Kafka client default idempotence policy.",
			"enabled":  "Forces idempotent producer sequence numbers (requires `acks=all`).",
			"disabled": "Disables producer idempotence.",
		},
	},
	{
		Path:         "config.kafka.transactional_id",
		WhatItDoes:   "Stable producer `transactional.id` enabling atomic multi-partition writes across `kafka_produce` steps.",
		Implications: "Keep `transactional_id` unique per VUser (`{{var.vuser_id}}`) if multiple VUsers run concurrently so they don't fence one another.",
	},
	{
		Path:         "config.kafka.partition_strategy",
		WhatItDoes:   "How `kafka_produce` selects the destination topic partition (default `key-hash`).",
		Implications: "Order-sensitive keys belong on `key-hash`; spread load evenly when keys are empty or skewed using `round-robin`.",
		OptionNotes: map[string]string{
			"key-hash":    "Hashes the record key deterministically (falls back to round-robin when key is empty).",
			"round-robin": "Distributes records evenly across topic partitions.",
			"explicit":    "Writes directly to the partition number specified on the produce action.",
		},
	},
	{
		Path:         "config.kafka.partitions",
		WhatItDoes:   "Default partition count provisioned when `config.kafka.mock` auto-creates topics (default 4).",
		Implications: "Applies only in in-memory mock mode; real clusters use their existing broker topic partition layout.",
	},
	{
		Path:         "config.kafka.serialization",
		WhatItDoes:   "Wire payload framing applied to Kafka record values (unset is raw bytes/UTF-8).",
		Implications: "When using `json_schema` or `avro`, supply either `schema_registry_url` + `subject` or a fixed `schema_id` + `schema`.",
		OptionNotes: map[string]string{
			"":            "Leaves record values unframed (`raw`).",
			"raw":         "Sends raw text/JSON/binary bytes verbatim.",
			"json_schema": "Frames JSON payloads with Confluent Schema Registry 5-byte magic + schema ID header.",
			"avro":        "Encodes Avro payloads with Confluent Schema Registry wire framing.",
		},
	},
	{
		Path:         "config.kafka.subject",
		WhatItDoes:   "Schema Registry subject name used to resolve or register schemas (defaults to `<topic>-value`).",
		Implications: "Override if your cluster follows RecordNameStrategy instead of TopicNameStrategy.",
	},
	{
		Path:         "config.kafka.schema",
		WhatItDoes:   "Inline Avro or JSON Schema definition document used to validate and serialize record payloads.",
		Implications: "Keep schemas aligned with the target Confluent Schema Registry version.",
	},
	{
		Path:         "config.kafka.schema_id",
		WhatItDoes:   "Pinned Confluent Schema Registry integer ID prepended in the 5-byte wire header.",
		Implications: "Avoids live Schema Registry lookups from load generators when the ID is known ahead of time.",
	},
	{
		Path:         "config.kafka.properties",
		WhatItDoes:   "Raw imported Kafka client key/value bag (non-executable; validation rejects non-empty maps).",
		Implications: "Imported JMeter drafts retain legacy properties for operator inspection; translate needed settings into typed `config.kafka.*` fields and clear this map.",
	},
	{
		Path:         "config.kafka.mock",
		WhatItDoes:   "Executes Kafka produce/consume steps against an in-memory mock broker instead of `-tags kafka_real` network brokers.",
		Implications: "Allows validating scripts without a Kafka cluster; always turn off before running real cluster benchmarks.",
	},

	// --- Event Hubs ---
	{
		Path:         "config.eventhubs.consumer_mode",
		WhatItDoes:   "Partition ownership strategy for Event Hubs observers (default `observer`).",
		Implications: "`processor` coordinates balanced lease ownership via Blob checkpoints (`checkpoint_container_url`), while `observer` performs lightweight single-step reads.",
		OptionNotes: map[string]string{
			"observer":  "Direct lightweight partition reader ideal for latency/end-to-end probe steps.",
			"processor": "Checkpoint-coordinated Event Processor consumer balanced across worker partitions.",
			"exclusive": "Claims exclusive epoch ownership (`owner_level`) over targeted partitions.",
		},
	},
	{
		Path:         "config.eventhubs.consumer_group",
		WhatItDoes:   "Event Hubs consumer group name (default `$Default`).",
		Implications: "Create dedicated non-default consumer groups per load test team so offset/checkpoint reads don't collide.",
	},
	{
		Path:         "config.eventhubs.checkpoint_container_url",
		WhatItDoes:   "Azure Blob Storage container URL storing partition lease/offset checkpoints in `processor` mode.",
		Implications: "Required when running distributed balanced Event Hubs processors.",
	},
	{
		Path:         "config.eventhubs.start_position",
		WhatItDoes:   "Where `eventhubs_consume` observers begin reading when no checkpoint exists (`latest` default).",
		Implications: "Set `earliest` to drain existing backlog events during functional verification.",
		OptionNotes: map[string]string{
			"latest":   "Starts reading new events arriving after connection open.",
			"earliest": "Starts reading from the oldest retained event in the partition.",
		},
	},
	{
		Path:         "config.eventhubs.owner_level",
		WhatItDoes:   "Numeric epoch owner priority used when `consumer_mode` is `exclusive` to fence older receivers.",
		Implications: "Any receiver connecting with a higher `owner_level` disconnects lower-epoch consumers on that partition.",
	},
	{
		Path:         "config.eventhubs.partition_key",
		WhatItDoes:   "Default hash-routing partition key attached to outbound Event Hubs events when per-step keys are omitted.",
		Implications: "One `partition_key` routes all VUsers to a single partition, and config fields do not expand per-VUser templates such as `{{fn.uuid()}}`. To spread throughput, set a templated `params.partition_key` on the step, or omit the key.",
	},
	{
		Path:         "config.eventhubs.partition_id",
		WhatItDoes:   "Pins sends/reads directly to a specific zero-based partition ID.",
		Implications: "Leave blank for automatic Event Hubs partition hashing unless testing single-partition limits.",
	},
	{
		Path:         "config.eventhubs.mock",
		WhatItDoes:   "Executes Event Hubs actions against a local in-memory mock hub instead of live Azure AMQP connections.",
		Implications: "Disable and build with `-tags eventhubs_real` when testing real Azure Event Hubs namespaces.",
	},
}
