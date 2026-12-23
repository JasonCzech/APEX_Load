package dsl

import (
	"maps"
	"strings"
)

// ConfigFieldRichHelp provides domain guidance and choice trade-offs for a
// canonical ScriptConfig field, kept separate from ConfigFieldMeta JSON wire
// payloads so GET /api/v1/dsl/config-catalog stays compact while cmd/dslschema
// and runtime-assistant services share one authoritative Go source.
type ConfigFieldRichHelp struct {
	Path         string            `json:"path"`
	WhatItDoes   string            `json:"what_it_does"`
	Implications string            `json:"implications,omitempty"`
	OptionNotes  map[string]string `json:"option_notes,omitempty"`
}

var coreConfigRichHelpEntries = []ConfigFieldRichHelp{
	{
		Path:         "config.base_url",
		WhatItDoes:   "Defines the default origin (scheme, host, and optional base path) prepended to relative action targets during replay.",
		Implications: "Absolute URLs inside individual steps bypass this value. During scenario or environment overrides, changing this single setting retargets every relative step in the script.",
	},
	{
		Path:         "config.run_logic.termination_mode",
		WhatItDoes:   "Sets how VUsers in this script decide when to stop executing iterations when no outer scenario rule overrides them.",
		Implications: "Duration-based runs simulate sustained concurrency over a fixed time window, while fixed iteration counts are better for deterministic smoke checks or exact batch volume.",
		OptionNotes: map[string]string{
			"":           "Unset lets the scenario or CLI run duration/iteration flags govern when VUsers stop.",
			"duration":   "VUsers loop until the configured test duration expires or a stop signal arrives.",
			"iterations": "Each VUser exits once it completes the configured iteration count (as a scenario group override, the group stops after its iterations while the scenario timer still governs the run).",
		},
	},
	{
		Path:         "config.run_logic.iterations",
		WhatItDoes:   "Sets the fixed number of main action iterations each VUser executes when running by iteration count (0 runs continuously for the test duration).",
		Implications: "During single-VUser debugging, leaving this at 0 or 1 keeps runs quick; in load scenarios, setting a positive count caps total work per VUser even if time remains.",
	},
	{
		Path:         "config.run_logic.workload_model",
		WhatItDoes:   "Selects between a closed concurrency loop (fixed VUser threads/goroutines) and an open arrival-rate scheduler.",
		Implications: "Closed workloads throttle naturally when server latency rises because each VUser waits for its response before starting the next request (coordinated omission risk). Open workloads launch iterations on schedule regardless of response time until max_in_flight is reached.",
		OptionNotes: map[string]string{
			"closed": "Each VUser runs serially and waits for its own previous iteration to finish before pacing and starting the next.",
			"open":   "Starts new iterations according to target TPS and arrival_process independently of active response times, modeling true external arrival pressure.",
		},
	},
	{
		Path:         "config.run_logic.max_in_flight",
		WhatItDoes:   "Caps concurrent open-model iterations allowed on each load generator; excess scheduled arrivals are shed rather than queuing unboundedly.",
		Implications: "Only applies when workload_model is open. Setting 0 lets the engine derive a bound from the generator's share of target TPS; setting a tight explicit ceiling protects generator memory during severe target slowdowns.",
	},
	{
		Path:         "config.run_logic.auto_transactions",
		WhatItDoes:   "Controls whether the engine automatically emits synthetic transaction timings without explicit start/end transaction steps.",
		Implications: "Enabling automatic wrapping populates transaction tables for imported or quick drafts, but can add noisy cardinality when scripts already wrap business steps in explicit transactions.",
		OptionNotes: map[string]string{
			"none":          "Only explicit script transactions and per-request HTTP metrics are recorded.",
			"per_action":    "Each step in the main action phase is timed and reported under its own transaction name.",
			"per_iteration": "Each full pass through the action phase is reported as a single iteration transaction.",
		},
	},
	{
		Path:         "config.run_logic.block_scheduling",
		WhatItDoes:   "Records the source block-scheduling mode preserved during LoadRunner/JMeter import.",
		Implications: "Block execution order still comes from run_logic.blocks and each block's own scheduling mode. On Java VUser scripts, any value other than sequential disables shared-JVM pooling.",
		OptionNotes: map[string]string{
			"sequential": "Preserves sequential block metadata and keeps Java VUser shared-JVM pooling eligible.",
			"random":     "Preserves randomized block weighting metadata from the imported script; disables Java VUser shared-JVM pooling.",
			"percentage": "Preserves percentage-split block metadata from the imported script; disables Java VUser shared-JVM pooling.",
		},
	},
	{
		Path:         "config.pacing.type",
		WhatItDoes:   "Controls how long a VUser pauses between completing one iteration and starting the next.",
		Implications: "Inter-iteration pacing stabilizes iteration arrival rates and prevents fast VUsers from spinning tight CPU/network loops on errors or cached responses.",
		OptionNotes: map[string]string{
			"none":            "Start the next iteration immediately with zero inter-iteration wait.",
			"fixed_delay":     "Wait an exact fixed duration (delay_ms) after each iteration ends.",
			"random_delay":    "Wait a random duration between min_delay_ms and max_delay_ms after each iteration ends.",
			"fixed_interval":  "Maintain a fixed start-to-start period (interval_ms); slower iterations compress the pause and overruns start immediately.",
			"random_interval": "Maintain a random start-to-start period between min_interval_ms and max_interval_ms.",
			"tps":             "Pace iteration launches toward an aggregate target iterations-per-second rate across assigned generators.",
			"quota":           "Throttle LLM/API iteration starts against configured token-per-minute (TPM) and request-per-minute (RPM) budgets.",
		},
	},
	{
		Path:         "config.pacing.delay_ms",
		WhatItDoes:   "Sets the fixed pause in milliseconds after one iteration finishes and before the next begins when pacing mode is fixed_delay.",
		Implications: "Higher delays lower per-VUser throughput while keeping idle connections open up to idle_timeout_ms.",
	},
	{
		Path:         "config.pacing.interval_ms",
		WhatItDoes:   "Sets the target start-to-start period in milliseconds between consecutive iterations when pacing mode is fixed_interval.",
		Implications: "Keeps throughput steady when response times vary, provided iteration execution time stays below interval_ms. If an iteration overruns the interval, the next starts immediately.",
	},
	{
		Path:         "config.pacing.tps",
		WhatItDoes:   "Sets the aggregate target iterations per second for the script/group when pacing mode is tps.",
		Implications: "The controller divides target TPS evenly across generators running the group. Achieving sustained TPS in closed mode still requires enough VUsers (`concurrency >= TPS * avg_iteration_latency_s`).",
	},
	{
		Path:         "config.pacing.arrival_process",
		WhatItDoes:   "Selects the statistical distribution of inter-arrival gaps between scheduled open-workload iterations.",
		Implications: "Applies only to open workloads; closed workloads pace uniformly regardless of this setting.",
		OptionNotes: map[string]string{
			"uniform": "Spaces arrivals evenly at constant intervals; useful for smooth steady-state baseline curves.",
			"poisson": "Uses memoryless exponential inter-arrival gaps matching independent human/API traffic.",
			"gamma":   "Uses a Gamma distribution controlled by burstiness shape k > 0 to model clustered micro-bursts (k < 1) or sub-Poisson regularity (k > 1).",
		},
	},
	{
		Path:         "config.pacing.quota.adaptive_aimd",
		WhatItDoes:   "Automatically scales request pacing using additive-increase / multiplicative-decrease feedback when targets return HTTP 429 or rate-limit headers.",
		Implications: "Useful for LLM inference or strict API gateways to discover sustainable headroom automatically without failing the whole run on transient 429 bursts.",
	},
	{
		Path:         "config.think_time.type",
		WhatItDoes:   "Controls how think-time waits between actions are evaluated inside each VUser iteration.",
		Implications: "Think time simulates user reading/form-entry pauses inside a session. Removing all think time cuts per-VUser memory/goroutine occupancy time while sharply raising request concurrency per VUser.",
		OptionNotes: map[string]string{
			"none":              "Disables script-level think time unless individual actions carry forced waits.",
			"fixed":             "Sleeps mean_ms for every think-time step.",
			"recorded":          "Replays think times using the configured mean/step wait baseline scaled by multiplier and cap.",
			"random_percentage": "Samples uniformly between min_percent and max_percent of mean_ms.",
			"gaussian":          "Samples normally around mean_ms with std_ms deviation, clamped to optional min_ms/max_ms.",
			"normal":            "Alias for gaussian distribution around mean_ms with std_ms deviation.",
			"uniform":           "Samples uniformly between min_ms and max_ms.",
			"exponential":       "Samples exponentially around mean_ms (or midpoint of min_ms/max_ms when mean_ms is 0), producing realistic occasional long pauses.",
		},
	},
	{
		Path:         "config.think_time.distribution",
		WhatItDoes:   "Overrides the sampling distribution when computing think times in non-fixed modes.",
		Implications: "Choosing exponential shifts think time from uniform spread to a heavy-tailed distribution matching realistic user hesitation spikes.",
		OptionNotes: map[string]string{
			"uniform":     "Uses each mode's standard configured sampling curve (default uniform bounds unless gaussian/normal).",
			"exponential": "Forces exponential sampling around mean_ms (or midpoint of min_ms and max_ms) even if another mode is chosen.",
		},
	},
	{
		Path:         "config.think_time.mean_ms",
		WhatItDoes:   "Sets the center or fixed think-time duration in milliseconds before scaling by multiplier.",
		Implications: "Directly extends iteration cycle time and keeps stateful sessions/connections alive longer between requests.",
	},
	{
		Path:         "config.think_time.multiplier",
		WhatItDoes:   "Multiplies computed think times by a positive scale factor (1.0 preserves authored values; < 1 speeds up, > 1 slows down).",
		Implications: "Lets you compress or stretch recorded user pacing uniformly without rewriting every action step.",
	},
	{
		Path:         "config.think_time.limit_ms",
		WhatItDoes:   "Applies a hard upper ceiling in milliseconds to any think-time delay after scaling (0 disables the cap).",
		Implications: "Prevents tail outliers from gaussian or exponential sampling from stalling VUsers past session/load-stage windows.",
	},
	{
		Path:         "config.think_time.ignore",
		WhatItDoes:   "Skips all non-forced inter-action think times while leaving inter-iteration pacing intact.",
		Implications: "Useful for stress testing maximum server throughput per VUser; actions with force enabled still wait verbatim.",
	},
	{
		Path:         "config.http.version",
		WhatItDoes:   "Selects the HTTP wire-protocol policy and ALPN/QUIC negotiation rules for HTTP-family requests.",
		Implications: "Multiplexing protocols (HTTP/2, HTTP/3) behave very differently from HTTP/1.1 connection-per-stream limits; HTTPS and TLS constraints vary per mode.",
		OptionNotes: map[string]string{
			"":        "Automatic: uses HTTP/1.1 by default and opportunistically negotiates HTTP/2 (h2) over TLS via ALPN when supported.",
			"1.1":     "Pins HTTP/1.1 only (`ForceAttemptHTTP2` off), creating separate TCP/TLS sockets for concurrent transfers just like legacy HTTP clients.",
			"2":       "Requires HTTP/2 with no HTTP/1.1 fallback (`h2` ALPN on HTTPS, prior-knowledge `h2c` on plain HTTP). Requires TLS 1.2 or higher for HTTPS targets.",
			"auto+h3": "Runs TCP HTTP/1.1 or HTTP/2 initially and upgrades per origin to HTTP/3 (QUIC) when advertised via Alt-Svc; falls back to TCP on blocked UDP, custom proxies, or integrated auth.",
			"3":       "Requires HTTP/3 over QUIC with no TCP fallback. Demands `https://` targets and TLS maximum version 1.3 (or unset), and forbids custom proxies or NTLM/Negotiate auth.",
		},
	},
	{
		Path:         "config.http.keep_alive",
		WhatItDoes:   "Controls whether a VUser reuses persistent HTTP/1.1/HTTP/2 TCP connections across requests.",
		Implications: "Enabled (default) models real browsers and avoids ephemeral port exhaustion under load. Disabling forces a fresh TCP three-way handshake and full TLS handshake on every request.",
	},
	{
		Path:         "config.http.max_conns_per_host",
		WhatItDoes:   "Bounds concurrent active connections a single VUser can open simultaneously to one host.",
		Implications: "Engine default is 100. Setting 6 mirrors classic browser parallel-download limits over HTTP/1.1; raising it lets async or page-resource batches fan out at the cost of extra sockets per VUser.",
	},
	{
		Path:         "config.http.max_idle_conns",
		WhatItDoes:   "Caps idle keep-alive sockets retained in each VUser's HTTP connection pool (capped at 32 by the engine).",
		Implications: "Engine default is 4. Higher values keep connections warm across multi-host flows; lowering to 1 shrinks file-descriptor usage when running thousands of VUsers per pod.",
	},
	{
		Path:         "config.http.dns_cache",
		WhatItDoes:   "Caches resolved hostname IP addresses locally per VUser rather than relying solely on OS/resolver lookups for every dial.",
		Implications: "Default off respects short DNS TTLs and cloud load-balancer rotation (ALB/NLB IP shifts). Enabling stabilizes repeated dials and simulates browser-session DNS pinning at the risk of missing mid-test DNS failovers.",
	},
	{
		Path:         "config.http.connect_timeout_ms",
		WhatItDoes:   "Limits how long dialing the TCP socket can wait before failing the request.",
		Implications: "Engine default is 30,000 ms. Tightening this catches saturated SYN queues and unhealthy backends early rather than tying up VUsers for half a minute.",
	},
	{
		Path:         "config.http.request_timeout_ms",
		WhatItDoes:   "Sets the end-to-end deadline for a single HTTP request/response exchange.",
		Implications: "Engine default is 60,000 ms. Covers connection setup, headers, and response transfer; lower values enforce SLO bounds per step, while large file/streaming APIs may need higher headroom.",
	},
	{
		Path:         "config.http.tls_timeout_ms",
		WhatItDoes:   "Limits how long the TLS handshake is allowed to take after TCP connects.",
		Implications: "Engine default is 10,000 ms. Handshake timeouts isolate CPU-saturated TLS terminators or firewall/mTLS stalls cleanly from application processing delays.",
	},
	{
		Path:         "config.http.idle_timeout_ms",
		WhatItDoes:   "Sets how long an unused keep-alive connection stays in the pool before closing cleanly.",
		Implications: "Engine default is 90,000 ms. Set this slightly shorter than your server or load balancer's idle close timer to avoid sporadic EOF races on reused sockets.",
	},
	{
		Path:         "config.http.max_redirects",
		WhatItDoes:   "Caps how many HTTP 3xx redirect hops each request follows automatically.",
		Implications: "Default is 10; 0 or -1 returns the 3xx response unfollowed for manual inspection. The engine always refuses insecure HTTPS-to-HTTP downgrade redirects.",
	},
	{
		Path:         "config.http.tls.min_version",
		WhatItDoes:   "Sets the lowest TLS protocol version the VUser client will offer or accept during TLS handshakes.",
		Implications: "Engine default is TLS 1.2 (`1.2`), and `max_version` must be at least `min_version`. Setting a lower minimum widens compatibility only if the server itself downgrades; setting `1.3` restricts handshakes to TLS 1.3 only.",
		OptionNotes: map[string]string{
			"1.0": "Permits deprecated TLS 1.0 alongside newer versions only for legacy test targets; vulnerable to legacy downgrade weaknesses and rejected by modern servers.",
			"1.1": "Permits deprecated TLS 1.1 alongside newer versions for older appliances; modern browsers and compliance standards forbid TLS 1.1 in production.",
			"1.2": "Enterprise baseline (engine default): works across virtually all HTTP/1.1 and HTTP/2 targets with modern AEAD ciphers.",
			"1.3": "Enforces TLS 1.3 only: eliminates an extra handshake round trip (1-RTT) and disables legacy ciphers, but fails against older TLS 1.2-only backends.",
		},
	},
	{
		Path:         "config.http.tls.max_version",
		WhatItDoes:   "Caps the highest TLS protocol version negotiated during handshakes.",
		Implications: "Default is TLS 1.3 (`1.3`). Restricting maximum TLS version directly constrains higher HTTP versions: HTTPS HTTP/2 fails below TLS 1.2, and HTTP/3 (QUIC) requires TLS 1.3.",
		OptionNotes: map[string]string{
			"1.0": "Caps handshakes at TLS 1.0; incompatible with HTTPS HTTP/2 (`2`) and HTTP/3 (`3` / `auto+h3` QUIC).",
			"1.1": "Caps handshakes at TLS 1.1; incompatible with HTTPS HTTP/2 (`2`) and HTTP/3 (`3` / `auto+h3` QUIC).",
			"1.2": "Caps handshakes at TLS 1.2; works for HTTP/1.1 and HTTP/2 (`2`), but rejects exact HTTP/3 (`3`) and keeps `auto+h3` on TCP.",
			"1.3": "Allows full TLS 1.3 negotiation (default) and satisfies HTTP/3 (QUIC) transport requirements.",
		},
	},
	{
		Path:         "config.http.tls.insecure_skip_verify",
		WhatItDoes:   "Disables X.509 certificate chain and hostname verification against server TLS certificates.",
		Implications: "Convenient for disposable lab targets with self-signed certs, but masks expired certificates and MITM tampering. Prefer configuring `ca_cert_file` instead of skipping verification in realistic environments.",
	},
	{
		Path:         "config.http.proxy_mode",
		WhatItDoes:   "Determines whether outbound HTTP requests connect directly or route through a corporate/forward proxy.",
		Implications: "Proxy routing forces traffic onto TCP (`auto+h3` skips QUIC and exact HTTP/3 rejects custom proxy URLs).",
		OptionNotes: map[string]string{
			"":       "Default/auto: routes through `config.http.proxy.url` if set, otherwise follows the fleet default (`APEXLOAD_HTTP_PROXY_MODE_DEFAULT`: `none` connects directly, `system` uses the environment proxy).",
			"none":   "Always connects directly to target hosts, ignoring any saved proxy URL or process proxy environment variables.",
			"system": "Snapshots the controller/generator process `HTTP_PROXY`/`HTTPS_PROXY` and `NO_PROXY` environment settings when VUsers initialize.",
			"custom": "Requires an explicit `config.http.proxy.url` (`http://`, `https://`, `socks5://`, or `socks5h://`) with optional bypass hosts.",
			"pac":    "Fetches and evaluates the Proxy Auto-Config script at `config.http.proxy.pac_url`.",
		},
	},
	{
		Path:         "config.http.auth.type",
		WhatItDoes:   "Sets the default HTTP authentication scheme applied to requests that do not override auth locally.",
		Implications: "Integrated schemes (`ntlm`, `negotiate`, `negotiate_any`) remain on TCP and are incompatible with exact HTTP/3 (`3`).",
		OptionNotes: map[string]string{
			"":              "No default script-level Authorization header or challenge handler is attached.",
			"basic":         "Sends RFC 7617 Base64 `Authorization: Basic` credentials on matching hosts.",
			"bearer":        "Attaches `Authorization: Bearer <token>` on matching hosts.",
			"digest":        "Answers HTTP 401/407 Digest challenges with hashed challenge responses.",
			"ntlm":          "Challenge-driven NTLM authentication (never sends credentials pre-challenge).",
			"negotiate":     "Challenge-driven SPNEGO/Negotiate carrying NTLM (Kerberos is not supported).",
			"negotiate_any": "LoadRunner `web_set_user` style: answers NTLM, Negotiate (NTLM), Basic, or Digest challenges based on the server's `WWW-Authenticate` header.",
		},
	},
	{
		Path:         "config.http.cookies_enabled",
		WhatItDoes:   "Enables a per-VUser HTTP cookie jar that stores Set-Cookie headers and replays matching cookies on subsequent requests.",
		Implications: "Enabled by default so stateful login sessions work automatically across steps. Disable only for intentionally stateless API benchmarks.",
	},
	{
		Path:         "config.http.clear_cookies_per_iteration",
		WhatItDoes:   "Resets each VUser's HTTP cookie jar cleanly at the beginning of every main action iteration.",
		Implications: "Simulates brand-new unauthenticated user sessions on every loop when scripts re-login each iteration; leave off if `init` logs in once for all iterations.",
	},
	{
		Path:         "config.http.cache_enabled",
		WhatItDoes:   "Enables a per-VUser in-memory HTTP response cache respecting Cache-Control, ETag, and Last-Modified headers.",
		Implications: "Simulates repeat static-asset cache hits (up to bounded VUser/process memory budgets) rather than re-downloading unchanged assets every iteration.",
	},
	{
		Path:         "config.browser_emulation.mode",
		WhatItDoes:   "Controls browser-like User-Agent and browser cache simulation overrides for HTTP-transport scripts.",
		Implications: "When a mode is active, its resolved User-Agent overrides `config.http.user_agent`, and its cache flags override HTTP response caching.",
		OptionNotes: map[string]string{
			"":         "Leaves HTTP headers and cache behavior governed solely by `config.http` settings.",
			"specific": "Synthesizes a User-Agent string from the selected browser_type, browser_version, and platform.",
			"custom":   "Sends the exact string configured in `custom_user_agent` as the default User-Agent header.",
		},
	},
	{
		Path:         "config.browser.engine",
		WhatItDoes:   "Chooses the real Playwright browser engine used to execute `browser` protocol actions.",
		Implications: "Chromium is installed by default on runners; WebKit requires Playwright WebKit runtime binaries on the controller and generators.",
		OptionNotes: map[string]string{
			"chromium": "Runs actions in headless/headed Chromium with full Web Vitals, trace, and QUIC metrics support.",
			"webkit":   "Runs actions in WebKit to approximate Safari rendering and networking behavior.",
		},
	},
	{
		Path:         "config.browser.download_resources",
		WhatItDoes:   "Controls whether real-browser steps fetch page sub-resources (scripts, images, stylesheets, fonts).",
		Implications: "Blocking or restricting sub-resources slashes generator CPU/bandwidth per browser VUser at the expense of page-load fidelity.",
		OptionNotes: map[string]string{
			"all":      "Downloads all page resources normally like a real browser.",
			"recorded": "Loads only sub-resources matching captured recording evidence; requires recorded-resource metadata to run.",
			"none":     "Skips secondary sub-resources and loads only the primary document/navigation target.",
		},
	},
	{
		Path:         "config.error_handling.continue_on_error",
		WhatItDoes:   "Sets whether a VUser keeps running later steps in the same iteration after an action fails.",
		Implications: "Continuing can uncover downstream resilience issues, whereas stopping an iteration avoids cascading 401/correlation failures once login or setup fails.",
	},
	{
		Path:         "config.error_handling.max_retries",
		WhatItDoes:   "Sets how many times a failed action is retried automatically before reporting an error (0–10).",
		Implications: "Retries mask transient network glitches from iteration failure rates but amplify load on struggling backends (`1 + max_retries` total attempts). Stateful persistent Java VUser lifecycle steps do not retry mid-invocation.",
	},
	{
		Path:         "config.error_handling.retry_backoff",
		WhatItDoes:   "Determines the wait progression between retry attempts when `max_retries > 0`.",
		Implications: "Exponential or retry-after backoff prevents thundering-herd retry storms against overloaded targets.",
		OptionNotes: map[string]string{
			"fixed":       "Waits `retry_delay_ms` (default 1,000 ms if 0) identically between every retry.",
			"exponential": "Doubles wait duration on successive retries from `retry_delay_ms` (capped).",
			"retry_after": "Honors server `Retry-After` response headers (bounded by `retry_after_max_ms`), falling back to backoff otherwise.",
		},
	},
	{
		Path:         "config.log.level",
		WhatItDoes:   "Controls per-VUser runtime log verbosity emitted during debug and load runs.",
		Implications: "Extended logging is invaluable in single-VUser debugging (`parameter_substitution`, `data_returned`, trace) but creates heavy CPU, memory, and disk overhead at scale.",
		OptionNotes: map[string]string{
			"disabled": "Suppresses routine VUser execution logs to minimize overhead at high VUser counts.",
			"standard": "Logs errors, lifecycle events, and concise action milestones (engine default).",
			"extended": "Captures detailed substitution, headers/bodies (subject to `max_response_bytes`), and trace diagnostics; best kept for debugging or paired with `on_error_only`.",
		},
	},
	{
		Path:         "config.log.max_response_bytes",
		WhatItDoes:   "Caps response payload bytes buffered per entry for extended logs and snapshots (0 uses the engine default bound).",
		Implications: "Setting a small limit (for example 4096 bytes) keeps error logs readable and protects generator heap memory when endpoints return large JSON/HTML payloads.",
	},
	{
		Path:         "config.results.message_detail.mode",
		WhatItDoes:   "Controls whether HTTP-family request/response exchange payloads are captured into run archives for post-test inspection.",
		Implications: "Only supported on HTTP, SOAP, and Java-over-HTTP scripts. Sampling captures request/response details under strict item/byte caps (defaults: 128 items, 1 MiB/item, 16 MiB total).",
		OptionNotes: map[string]string{
			"off":      "Disables archive exchange payload capture (zero archive payload overhead).",
			"errors":   "Captures request/response details only for failed exchanges so post-test triage has failure evidence without high storage cost.",
			"sampled":  "Captures a configured percentage (`sample_rate`) of exchanges up to archive byte/item caps.",
			"adaptive": "Dynamically captures error exchanges plus sampled traffic within archive budget limits.",
		},
	},
}

var canonicalConfigRichHelp = func() []ConfigFieldRichHelp {
	combined := make([]ConfigFieldRichHelp, 0, len(coreConfigRichHelpEntries)+len(extendedConfigRichHelpEntries)+len(protocolConfigRichHelpEntries))
	combined = append(combined, coreConfigRichHelpEntries...)
	combined = append(combined, extendedConfigRichHelpEntries...)
	combined = append(combined, protocolConfigRichHelpEntries...)
	return combined
}()

var canonicalConfigRichHelpIndex = func() map[string]int {
	index := make(map[string]int, len(canonicalConfigRichHelp))
	for i, entry := range canonicalConfigRichHelp {
		index[entry.Path] = i
	}
	return index
}()

// ConfigRichHelp returns a copy of every authored rich-help entry in the
// runtime configuration catalog.
func ConfigRichHelp() []ConfigFieldRichHelp {
	out := make([]ConfigFieldRichHelp, len(canonicalConfigRichHelp))
	for i, entry := range canonicalConfigRichHelp {
		out[i] = cloneConfigFieldRichHelp(entry)
	}
	return out
}

// ConfigRichHelpForPath looks up rich contextual help for a canonical config
// path (with or without the leading "config." prefix).
func ConfigRichHelpForPath(path string) (ConfigFieldRichHelp, bool) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ConfigFieldRichHelp{}, false
	}
	if !strings.HasPrefix(trimmed, "config.") {
		trimmed = "config." + trimmed
	}
	idx, ok := canonicalConfigRichHelpIndex[trimmed]
	if !ok {
		return ConfigFieldRichHelp{}, false
	}
	return cloneConfigFieldRichHelp(canonicalConfigRichHelp[idx]), true
}

func cloneConfigFieldRichHelp(in ConfigFieldRichHelp) ConfigFieldRichHelp {
	out := in
	if in.OptionNotes != nil {
		out.OptionNotes = maps.Clone(in.OptionNotes)
	}
	return out
}
