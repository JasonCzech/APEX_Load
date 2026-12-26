# DSL Action Reference

Generated from the action catalog in `pkg/dsl` — do not edit by hand.
Regenerate with `go generate ./pkg/dsl` (or `go run ./cmd/dslschema`).

Template variables (`{{run.id}}`, `{{env.KEY}}`, `{{data.source.col}}`, `{{var.name}}`, `{{fn.uuid()}}`)
are expanded in string fields at runtime. Legacy `loadrunner_*` action types resolve
to their `source_*` equivalents.

## Common fields (all action types)

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `pacing_ids` | array |  | Source sampler schedule identities; requires JMeter messaging compatibility. Currently execution-gated pending runtime conformance. |
| `name` | string | yes | Unique step name; used in transaction reporting and issue labels. |
| `type` | string | yes | Action type discriminator; see the per-protocol action catalog. |
| `think_time` | object |  | Per-action think-time override (type, mean_ms, ...). |
| `think_time_after` | bool |  | Apply think time after this action completes. |
| `extractors` | array |  | Response extractors: {name, source, type, expression, on_miss, default_value, mode, save_offset, save_length, convert, scope, dfes}. HTTP source: "body" (default), "header" (named header, or regex/boundary over the flattened headers), "all" (regex, regex_count, regex_ordinal or boundary over the flattened headers followed by the body, LoadRunner's default search scope), "cookies" (the same text types over the Set-Cookie header lines, LoadRunner's Scope=Cookies), "url" (the final request URL after redirects) or "status" (the final status code); url and status also accept type "" to save the whole value. HTTP scope widens or filters the responses searched (LoadRunner registrations search every response of a step): {redirects: include\|exclude (each redirect hop's status and headers), resources: include\|exclude (fetched resource responses), request_url and content_type (wildcard filters; * spans any text, ? one character, every other character is literal, case-insensitive; no wildcard = substring), header_names (limit header/all/cookies searches)}; responses are tried hops first, then the final response, then resources in arrival order, and the first match wins. Without scope only the final response is searched. HTTP dfes (body and all sources) transforms each searched response body in order before the expression runs (LoadRunner data-format extensions): base64, gzip, json_to_xml, xml_to_json, url_decode, url_encode, html_unescape, html_escape; a body a transform cannot read counts as a miss. on_miss: "fail" fails the request when nothing matches, "empty" assigns an empty string; "default" assigns default_value (including an explicitly empty default), also when a jsonpath extractor's response body is not JSON; mode "all" saves every match as name_1..name_N plus name_count; save_offset/save_length trim each value (bytes); convert post-processes it (url_encode \| url_decode \| html_decode \| html_url_encode). The behavior fields are honored by the HTTP protocol family. |
| `assertions` | array |  | Response assertions: {type, expected, value, max, case_insensitive, source}. expected and value may hold {{…}} references, resolved before the check; a status_code or status_code_not expected must then be an integer. HTTP supports status/time/body checks; text_contains, text_not_contains, text_matches and text_not_matches (value is literal text or an RE2 pattern; a parameter inside a pattern is matched literally; case_insensitive applies) over source "body" (default), "headers" (the raw header block, one "Name: value" CRLF line per value) or "all" (headers, a blank line, then the body), as LoadRunner's web_reg_find searches; plus header_contains (value is a case-insensitive header name; expected is a case-sensitive substring) and body_regex_capture_equals (value is a Go/RE2 pattern up to 4 KiB; expected equals the first capture group, or the full match when no group exists). aura_actions_success structurally verifies that the actual outgoing Aura request and response contain unique matching action IDs and SUCCESS states; malformed, incomplete, unknown or over-limit envelopes fail with bounded value-free evidence, and framework error responses (*/…/*ERROR*/ or an exception event) fail as invalid_session, client_out_of_sync or framework_error. Its optional expected, {"recorded": [{"ordinal", "state"}]}, lists actions that failed in the recording: a repeat failure is labelled "also failed in the recording", and config.http.aura_recorded_failures "accept_recorded" accepts one that ends in the recorded state. |
| `metadata` | object |  | Free-form metadata; importers preserve source details here. |
| `timeout_ms` | int |  | Per-action timeout override in milliseconds. |
| `max_redirects` | int |  | Per-action redirect-policy override (-1 disables). |
| `auth` | object |  | Per-action auth override: {type, username, password, token, domain}. HTTP types: basic (sent preemptively), bearer, digest, and the challenge-driven ntlm, negotiate (Negotiate carrying NTLM; domain prefixes the user) and negotiate_any (answers whichever Basic, Digest, NTLM or Negotiate challenge the server sends, as LoadRunner's web_set_user does; write DOMAIN\user for a domain). kerberos is not supported. |

## Engine actions (any protocol)

Valid in every script, including JMS, Kafka, and Event Hubs; these actions execute in the common engine lifecycle rather than protocol dispatch.

### `cache_clear`

Clears the VUser's simulated HTTP response cache at this point. Protocols without a response cache treat it as a no-op.

Effective protocols: http, soap, java_http

### `control_break`

Breaks out of the nearest enclosing control_loop (no-op outside a loop).

### `control_continue`

Skips to the next pass of the nearest enclosing control_loop (no-op outside a loop).

### `control_if`

Conditional block: runs control.steps when the condition holds, control.else otherwise.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `control` | object | yes | Branch body: {condition, steps, else}. condition may use legacy left/op/right or CEL expr over var/data/env. Requires steps or else. |

### `control_loop`

Loop block: repeats control.steps for a fixed count, for each row of a data source, or while a condition holds.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `control` | object | yes | Loop body: {condition, steps, count, max_iterations, for_each, do_while}. Mode precedence is for_each > count > condition; requires a for_each.source, a positive count, or a condition. condition may use legacy left/op/right or CEL expr over var/data/env. Each pass exposes a 1-based {{var.loop_index}} to the body and the condition (e.g. expr "int(var.loop_index) <= int(var.total)"). |
| `control.do_while` | bool |  | Condition mode only: run the body once before the predicate is first evaluated (post-test / run-at-least-once) instead of the default pre-test loop. Useful when the predicate depends on a variable the body itself produces. Ignored for count/for_each modes. |
| `control.for_each.source` | string |  | Data source name to iterate row-by-row. Required when using for_each mode; takes precedence over count and condition. |
| `control.for_each.var` | string |  | Var-namespace prefix each iterated row binds under: row column c is available to the body as {{var.<var>.c}}. Distinct from the per-VUser {{data.source.c}} binding. |
| `control.for_each.condition` | object |  | Optional per-row early-exit predicate {condition}. Iteration stops the first row this evaluates false (the row's columns are bound before it is checked). |

### `control_parallel`

Runs named, isolated protocol branches concurrently and merges extracted variables under var.parallel.<branch>.*.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `control.branches` | array | yes | Two or more uniquely named branches. Each branch contains name and steps. |
| `control.concurrency` | int |  | Maximum concurrently running branches. Defaults to 4 and cannot exceed 16. |
| `control.fail_fast` | bool |  | Cancel sibling branches after the first failure. Defaults to false. |

### `control_switch`

Ordered conditional branches: executes the first matching case, or the default branch when none match.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `control` | object | yes | Switch body: {cases:[{condition,steps}], default:[...]}. Cases are evaluated in declaration order with existing CEL/legacy conditions. |
| `control.cases` | array | yes | One or more ordered first-match cases. Every case requires a condition and may contain nested actions. |
| `control.default` | array |  | Optional actions executed when no case matches. |

### `cookie_clear`

Clears every cookie in the VUser's HTTP session at this point (imported from web_cleanup_cookies). Protocols without a cookie store treat it as a no-op.

Effective protocols: http, soap, java_http

### `cookie_set`

Sets (or, with params.remove, expires) one cookie in the VUser's HTTP cookie store at this point (imported from web_add_cookie and web_remove_cookie). A later Set-Cookie from the server replaces it. Protocols without a cookie store treat it as a no-op.

Effective protocols: http, soap

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.name` | string | yes | Cookie name. |
| `params.value` | string |  | Cookie value; templates are resolved at run time. |
| `params.domain` | string |  | Domain the cookie is sent to, including subdomains; empty means host-only for the script's base URL host. |
| `params.path` | string |  | Cookie path; defaults to /. |
| `params.secure` | bool |  | Send only over HTTPS. |
| `params.remove` | bool |  | Expire the cookie instead of setting it. |

### `custom_call`

Imported custom/user C function; logged for manual review during replay.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.function` | string |  | Custom function name from the source script. |
| `params.args` | array |  | Positional arguments of the imported source function call. |

### `error_message`

Logs an error-level message rendered from value or a printf-style format.

Requires one of: `value`, `params.format`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `value` | string |  | Literal message. Required unless params.format is set. |
| `params.format` | string |  | Printf-style format rendered with params.args. |
| `params.args` | array |  | Arguments substituted into params.format. |

### `http_async_start`

Starts a background HTTP conversation (imported from web_reg_async_attributes, or recorded): params.request is sent repeatedly while the script continues, until http_async_stop or the end of the iteration, or once as a background request. Responses are recorded as "async <id>" (a background request's under its step's own name) and their extractors and callbacks run on the virtual user between actions. HTTP scripts only.

Effective protocols: http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.id` | string | yes | Conversation ID used by http_async_stop; at most 8 repeating conversations run per virtual user. |
| `params.pattern` | enum |  | poll sends the request every interval_ms, the first one as part of this step (its response is applied before the script continues); long_poll re-sends it as soon as a response arrives; push re-opens a streaming response (read as server-sent events, see params.stream on HTTP requests) when it ends; once sends it one time, a background request such as an app's logging or analytics call, recorded under its own name and ended by its response (no http_async_stop needed, and one waits for those still in flight; the same step may send it again while one is in flight; at most 16 are in flight per virtual user, and the next waits for the oldest). Defaults to poll. One of: `poll`, `long_poll`, `push`, `once`. |
| `params.interval_ms` | int |  | Poll interval in milliseconds; at least 100. Ignored by long_poll and push, which wait at least 100 ms between requests. |
| `params.request` | object | yes | The HTTP request action to repeat. Templates are resolved again after each response, so a value one response extracts is sent by the next request. |
| `control.branches` | array |  | Callback branches {name, steps} run on the virtual user, at most 64 steps each: on_request before the request is resolved again (at start and after each dispatch of responses), on_response after each response (var.async_response_status, var.async_response_success, var.async_response_body), on_body_chunk for each chunk of a streamed response (var.async_chunk: one server-sent event's data, or the whole body of a response that is not an event stream). var.async_conversation_id names the conversation; http_async_stop inside a callback ends the conversation after the callback. |

### `http_async_stop`

Stops a background HTTP conversation and applies its last responses (imported from web_stop_async).

Effective protocols: http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.id` | string | yes | Conversation ID given to http_async_start. |

### `http_connections_close`

Closes the VUser's idle pooled HTTP connections without interrupting active requests. Protocols without a connection pool treat it as a no-op.

Effective protocols: http, soap

### `http_sync`

Waits until a background conversation or a WebSocket message callback sets a variable (imported from web_sync), applying conversation responses and dispatching ws_on_message callbacks while it waits.

Effective protocols: http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.variable` | string | yes | Variable to wait for (without the var. prefix). |
| `params.value` | string |  | Value to wait for; without it any non-empty value ends the wait. |
| `params.timeout_ms` | int |  | Maximum wait in milliseconds; defaults to 10000. The step fails when it passes. |

### `live_table`

Performs an atomic operation on an explicitly bound run-scoped live table. Existing variables remain snapshots until read again.

Execution posture: `supported` — Requires an admitted live-table binding. Unmanaged runs and replay fail closed without an explicit isolated seed. Leases permit redelivery; they do not make external work exactly once.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.alias` | string | yes | Static alias of a trusted run binding; never a remote URL or table credential. |
| `params.operation` | enum | yes | Atomic live-table operation to execute (`read`, `next`, `push`, `pop`, `lease`, `renew`, `ack`, `release`, `update`, `increment`, `clear`, `rotate`, `create_column`, or `read_column`). One of: `read`, `next`, `push`, `pop`, `lease`, `renew`, `ack`, `release`, `update`, `increment`, `clear`, `rotate`, `create_column`, `read_column`. |
| `params.result_prefix` | string |  | Static var namespace prefix. Row fields appear under <prefix>.values.<column>; metadata includes status, revision, record_id and record_version. Bounded ranges use JSON rows/cells/columns. Missing results clear prior outputs. For lease, also identifies the private lease reference. |
| `params.record_id` | string |  | Stable native record ID; templates allowed. |
| `params.position` | int |  | One-based position for operations supporting positional access. |
| `params.columns` | array |  | Distinct static column identifiers. Required for column operations. |
| `params.values` | object |  | Column-to-string values. Missing keys remain absent; empty strings remain present. Managed secrets are prohibited. |
| `params.expected` | object |  | Expected column values for supported conditional operations. |
| `params.expected_version` | string |  | Required native update or clear version as a positive decimal string or template. |
| `params.delta` | int64 |  | Signed 64-bit increment, as a number or a decimal string; overflow and nonnumeric cells fail. |
| `params.lease_ref` | string |  | Private lease reference created by an earlier lease action's result_prefix. Tokens are never exposed as variables. |
| `params.lease_ms` | int |  | Lease/renew duration, at most 300000 ms; zero uses the admitted binding duration. |
| `params.wait_ms` | int |  | Bounded empty-table wait for read/next/pop/lease, at most 60000 ms. |
| `params.limit` | int |  | Maximum range rows or column cells returned, at most 1000. |
| `params.cursor` | string |  | Named shared sequential cursor for next; omitted uses the table-wide cursor. |
| `params.on_empty` | enum |  | Empty/missing result policy; defaults to error. Outputs are cleared in either case. One of: `error`, `skip`. |
| `params.on_condition` | enum |  | Failed comparison policy; defaults to error. One of: `error`, `skip`. |

Operations (`params.operation`):

| Value | Operation | Requires | Also accepts |
|-------|-----------|----------|--------------|
| `read` | Read a row by ID or position | one of `params.record_id` or `params.position` | `params.result_prefix`, `params.columns`, `params.limit`, `params.wait_ms`, `params.on_empty` |
| `next` | Read the next row |  | `params.result_prefix`, `params.columns`, `params.cursor`, `params.wait_ms`, `params.on_empty` |
| `read_column` | Read a column | `params.columns` | `params.result_prefix`, `params.position`, `params.limit`, `params.on_empty` |
| `push` | Add a row | `params.values` | `params.result_prefix` |
| `update` | Update a row | `params.values`, one of `params.record_id` + `params.expected_version` or `params.position` | `params.result_prefix`, `params.expected`, `params.on_condition` |
| `increment` | Add to a number | `params.columns`, one of `params.record_id` or `params.position` | `params.result_prefix`, `params.delta`, `params.expected`, `params.on_condition` |
| `clear` | Clear cells in a row | one of `params.record_id` + `params.expected_version` or `params.position` | `params.result_prefix`, `params.columns`, `params.expected`, `params.on_condition` |
| `pop` | Remove the next row |  | `params.result_prefix`, `params.columns`, `params.wait_ms`, `params.on_empty` |
| `lease` | Lease a row | `params.result_prefix` | `params.lease_ms`, `params.wait_ms`, `params.on_empty` |
| `renew` | Renew a lease | `params.lease_ref` | `params.result_prefix`, `params.lease_ms` |
| `ack` | Acknowledge a lease | `params.lease_ref` | `params.result_prefix` |
| `release` | Release a lease | `params.lease_ref` | `params.result_prefix` |
| `create_column` | Add a column | `params.columns` | `params.result_prefix` |
| `rotate` | Rotate columns |  | `params.result_prefix`, `params.columns`, `params.on_empty` |

### `native_javascript`

Executes literal JavaScript in an isolated host worker with declared native data services.

Execution posture: `supported` — Requires native_javascript_v1 on the execution host. Linux memory/CPU limits, four concurrent workers, bounded source and results. No filesystem, environment or network APIs; compose target actions in the surrounding DSL.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.source` | string | yes | Literal JavaScript function body receiving input and apex. Never template-expanded. At most 128 KiB. |
| `params.inputs` | object |  | JSON object resolved once before execution, at most 64 KiB and depth 16. Guest strings remain literal. |
| `params.result_prefix` | string |  | Static output variable prefix. Return a JSON object of at most 64 KiB and 128 fields; fields are stored beneath this prefix. |
| `params.timeout_ms` | int |  | Whole-worker wall time, including service waits; default 5000 ms. |

### `rendezvous`

Synchronization barrier: VUsers wait until the rendezvous point is reached.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.scope` | enum |  | Local by default; distributed_group uses the admitted group across generators. One of: `local`, `distributed_group`. |
| `params.key` | string |  | Unique static action identity required for distributed_group. |
| `params.percent` | int |  | Distributed participant percentage (1..100), rounded up; mutually exclusive with count. |
| `params.on_timeout` | enum |  | Required explicit timeout outcome for distributed_group. One of: `fail`, `continue`. |
| `params.count` | int |  | Participants to wait for; defaults to all VUsers. Must be greater than zero. |
| `params.timeout_ms` | int |  | Maximum wait in milliseconds; zero or greater. |

### `review_required`

Authoring placeholder for a step that must be resolved by a human before launch; not dispatched by the engine.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.reason` | string |  | Why the step needs review. |

### `source_database`

Placeholder for an imported database call; logged for review during replay.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.function` | string |  | Imported database function from the source script. |
| `params.args` | array |  | Positional arguments of the imported source function call. |

### `source_external`

Placeholder for an imported external/DLL call; logged for manual review during replay.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.function` | string |  | Imported external function from the source script. |
| `params.args` | array |  | Positional arguments of the imported source function call. |

### `source_json`

Replays an imported JSON document operation, saving the result into a variable.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.function` | string |  | Imported JSON function from the source script. |
| `params.args` | array |  | Positional arguments of the imported source function call. |
| `params.save_param` | string |  | Variable name receiving the extracted value. |

### `source_message`

Logs an informational message from an imported script (lr_output_message family).

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `value` | string |  | Literal message. Used when params.format is absent. |
| `params.format` | string |  | Printf-style format rendered with params.args. |
| `params.args` | array |  | Arguments substituted into params.format. |
| `params.level` | enum |  | Log level; defaults to info. One of: `debug`, `info`, `error`. |
| `params.status_message` | bool |  | Also publish the message as the VUser status. |

### `source_metric`

Records a user-defined data point imported from a source script (lr_user_data_point).

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.function` | string |  | Imported metric function; args carry the metric name and value. |
| `params.args` | array |  | Positional arguments of the imported source function call. |

### `source_parameter`

Replays imported parameter operations (lr_save_string, lr_param_sprintf, lr_param_increment, ...).

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.function` | string |  | Imported parameter function, e.g. lr_save_string, lr_save_var, lr_param_sprintf. |
| `params.args` | array |  | Positional arguments of the imported source function call. |
| `params.save_param` | string |  | Variable name receiving the result when the function does not name one. |

### `source_review`

Imported step that converted with caveats; logged for manual review during replay.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.function` | string |  | Original source function awaiting review. |
| `params.args` | array |  | Positional arguments of the imported source function call. |

### `source_runtime`

Replays an imported runtime-control call (lr_abort, lr_exit, IP-spoofing toggles, ...).

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.function` | string |  | Imported runtime function name, e.g. lr_abort, lr_exit, lr_enable_ip_spoofing. |
| `params.args` | array |  | Positional arguments of the imported source function call. |

### `source_secret`

Replays an imported secret/credential operation (lr_decrypt family).

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.function` | string |  | Imported secret function from the source script. |
| `params.args` | array |  | Positional arguments of the imported source function call. |

### `source_timer`

Starts or ends a named timer imported from a source script (lr_start_timer/lr_end_timer).

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.function` | string |  | Imported timer function: lr_start_timer or lr_end_timer. |
| `params.args` | array |  | Positional arguments of the imported source function call. |

### `source_transaction`

Starts, ends, or annotates a named transaction imported from a source script.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.function` | string |  | Imported transaction function, e.g. lr_start_transaction, lr_end_transaction, lr_fail_trans_with_error. |
| `params.args` | array |  | Positional arguments of the imported source function call. |

### `source_verification`

Registers, pauses, or resumes a positional per-VUser HTTP response check.

Effective protocols: http, soap

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.operation` | string | yes | register, pause, or resume |
| `params.id` | string | yes | Stable check ID |
| `params.text` | string |  | Literal substring or pattern to match in the captured response |
| `params.scope` | string |  | all, body, headers, noresource, or resource |
| `params.fail_if_found` | bool |  | When true, fail the check if the text matches instead of requiring a match |
| `params.case_insensitive` | bool |  | Perform ASCII case-insensitive substring matching |

### `source_xml`

Replays an imported XML document operation, saving the result into a variable.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.function` | string |  | Imported XML function from the source script. |
| `params.args` | array |  | Positional arguments of the imported source function call. |
| `params.save_param` | string |  | Variable name receiving the extracted value. |

## Protocol: appium

### `appium_activate_app`

Brings an app to the foreground, launching it if needed; timed until the Next screen's element (params.ready) shows when it names one.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.bundle_id` | string | yes | The app's bundle id (iOS) or package (Android). |
| `params.timeout_ms` | int |  | How long a settled step waits for its next screen, in milliseconds; defaults to config.appium.element_timeout_ms (15 seconds). It also bounds the command itself, at one minute plus this. |
| `params.settle` | enum |  | How the step is timed: ready (until the Next screen's element, params.ready, is found), stable (until the screen stops changing) or none (the whole step). Taps default to stable, or to ready when Next screen's element is set; app launches to ready when it is set, else none, as other steps. One of: `ready`, `stable`, `none`. |
| `params.ready` | string |  | An element that shows the next screen is ready; the step is timed until it is found. Name one that only the next screen has: on an iPad, a step whose element is already on the screen before its command is not timed, and no response-time target judges it. Errors and reports call this params.ready. |
| `params.ready_using` | enum |  | Locator strategy for Next screen's element (params.ready); defaults to accessibility id. One of: `accessibility id`, `id`, `name`, `xpath`, `class name`, `-ios predicate string`, `-ios class chain`, `-android uiautomator`. |

### `appium_execute`

Runs an Appium mobile command, such as mobile: swipe or mobile: scroll.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.script` | string | yes | The command, such as mobile: swipe. |
| `params.args` | object |  | The command's arguments, such as {"direction": "up"}. |
| `params.timeout_ms` | int |  | How long a settled step waits for its next screen, in milliseconds; defaults to config.appium.element_timeout_ms (15 seconds). It also bounds the command itself, at one minute plus this. |
| `params.settle` | enum |  | How the step is timed: ready (until the Next screen's element, params.ready, is found), stable (until the screen stops changing) or none (the whole step). Taps default to stable, or to ready when Next screen's element is set; app launches to ready when it is set, else none, as other steps. One of: `ready`, `stable`, `none`. |
| `params.ready` | string |  | An element that shows the next screen is ready; the step is timed until it is found. Name one that only the next screen has: on an iPad, a step whose element is already on the screen before its command is not timed, and no response-time target judges it. Errors and reports call this params.ready. |
| `params.ready_using` | enum |  | Locator strategy for Next screen's element (params.ready); defaults to accessibility id. One of: `accessibility id`, `id`, `name`, `xpath`, `class name`, `-ios predicate string`, `-ios class chain`, `-android uiautomator`. |

### `appium_launch_app`

Measures a cold or warm app launch: closes the app (cold) or sends it to the background (warm), starts it, and is timed until the next screen's element (an element of the app's start screen) shows.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.mode` | enum | yes | cold (close the app first, so the launch starts its process) or warm (send it to the background first, so the launch brings it back). One of: `cold`, `warm`. |
| `target` | string | yes | An element of the app's start screen that shows the app is ready to use; the launch is timed until it is found. Its accessibility id unless you choose another locator. In the script this is target. |
| `params.using` | enum |  | Locator strategy for Next screen's element (target); defaults to accessibility id. One of: `accessibility id`, `id`, `name`, `xpath`, `class name`, `-ios predicate string`, `-ios class chain`, `-android uiautomator`. |
| `params.bundle_id` | string |  | The app's bundle id (iOS) or package (Android); defaults to the session's appium:bundleId or appium:appPackage capability (also inside appium:options), then config.appium.app.id. Required when neither the capabilities (appium:appPackage, appium:bundleId or appium:app) nor config.appium.app name the app, and when appium:app comes with appium:autoLaunch false; on Android with appium:app alone the launch uses the app in front as the session opened (never the launcher or a system app), looked for again as each later session opens until found. On iOS appium:app alone does not name the app: set appium:bundleId or config.appium.app.id. |
| `params.activity` | string |  | Android only: the activity to start (".Main", a full class name, or package/class, the package being the launched app's); defaults to the session's appium:appActivity when the app is the session's (one a launch may not start leaves the app activated, with a note). On a UiAutomator2 session the activity is started with am start -W and the launch reports the OS's launch time (os_launch_ms); otherwise the app is activated and the OS reports none. |
| `params.timeout_ms` | int |  | How long to wait for the next screen's element after the start command, in milliseconds; defaults to config.appium.element_timeout_ms (15 seconds). |

### `appium_screenshot`

Takes a screenshot of the device for the step's evidence.

### `appium_tap`

Waits for an element on the device and taps it, timed until the next screen is ready.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | The element to tap. Its accessibility id unless params.using names another locator. |
| `params.using` | enum |  | Locator strategy; defaults to accessibility id. One of: `accessibility id`, `id`, `name`, `xpath`, `class name`, `-ios predicate string`, `-ios class chain`, `-android uiautomator`. |
| `params.timeout_ms` | int |  | How long to wait for the element, in milliseconds; defaults to config.appium.element_timeout_ms (15 seconds). It also bounds waiting for the next screen. |
| `params.settle` | enum |  | How the step is timed: ready (until the Next screen's element, params.ready, is found), stable (until the screen stops changing) or none (the whole step). Taps default to stable, or to ready when Next screen's element is set; app launches to ready when it is set, else none, as other steps. One of: `ready`, `stable`, `none`. |
| `params.ready` | string |  | An element that shows the next screen is ready; the step is timed until it is found. Name one that only the next screen has: on an iPad, a step whose element is already on the screen before its command is not timed, and no response-time target judges it. Errors and reports call this params.ready. |
| `params.ready_using` | enum |  | Locator strategy for Next screen's element (params.ready); defaults to accessibility id. One of: `accessibility id`, `id`, `name`, `xpath`, `class name`, `-ios predicate string`, `-ios class chain`, `-android uiautomator`. |

### `appium_terminate_app`

Closes an app, so the next iteration starts it fresh.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.bundle_id` | string | yes | The app's bundle id (iOS) or package (Android). |
| `params.timeout_ms` | int |  | How long a settled step waits for its next screen, in milliseconds; defaults to config.appium.element_timeout_ms (15 seconds). It also bounds the command itself, at one minute plus this. |

### `appium_type`

Waits for a text field on the device and types into it.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | The field to type into. Its accessibility id unless params.using names another locator. |
| `params.using` | enum |  | Locator strategy; defaults to accessibility id. One of: `accessibility id`, `id`, `name`, `xpath`, `class name`, `-ios predicate string`, `-ios class chain`, `-android uiautomator`. |
| `params.timeout_ms` | int |  | How long to wait for the element, in milliseconds; defaults to config.appium.element_timeout_ms (15 seconds). It also bounds waiting for the next screen. |
| `value` | string |  | The text to type; template variables are expanded. |
| `params.clear` | bool |  | Clear the field first. |
| `params.settle` | enum |  | How the step is timed: ready (until the Next screen's element, params.ready, is found), stable (until the screen stops changing) or none (the whole step). Taps default to stable, or to ready when Next screen's element is set; app launches to ready when it is set, else none, as other steps. One of: `ready`, `stable`, `none`. |
| `params.ready` | string |  | An element that shows the next screen is ready; the step is timed until it is found. Name one that only the next screen has: on an iPad, a step whose element is already on the screen before its command is not timed, and no response-time target judges it. Errors and reports call this params.ready. |
| `params.ready_using` | enum |  | Locator strategy for Next screen's element (params.ready); defaults to accessibility id. One of: `accessibility id`, `id`, `name`, `xpath`, `class name`, `-ios predicate string`, `-ios class chain`, `-android uiautomator`. |

### `appium_wait`

Waits until an element shows on the device, optionally with some text; the element's text is the step's response.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | The element to wait for. Its accessibility id unless params.using names another locator. |
| `params.using` | enum |  | Locator strategy; defaults to accessibility id. One of: `accessibility id`, `id`, `name`, `xpath`, `class name`, `-ios predicate string`, `-ios class chain`, `-android uiautomator`. |
| `params.timeout_ms` | int |  | How long to wait for the element, in milliseconds; defaults to config.appium.element_timeout_ms (15 seconds). |
| `params.text` | string |  | Text the element must contain. |

## Protocol: browser

### `browser_back`

Navigates the current page to the previous browser-history entry.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.wait_until` | enum |  | Navigation readiness point; defaults to Playwright's load event. One of: `load`, `domcontentloaded`, `networkidle`, `commit`. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_check`

Sets a checkbox or radio element to checked or unchecked.

Requires one of: `target`, `selector`, `object_ref`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Element locator; target, selector, or object_ref is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `object_ref` | string |  | Object-repository binding: a logical object name ("name" or "repoID:name") resolved on the controller at script preparation into a concrete selector plus ranked fallbacks. Alternative to an inline selector. |
| `value` | string |  | Desired state. Use false/unchecked to uncheck; defaults to true. |
| `params.checked` | bool |  | Desired checked state; overrides value when present. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_click`

Clicks an element.

Requires one of: `target`, `selector`, `object_ref`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Element locator; target, selector, or object_ref is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `object_ref` | string |  | Object-repository binding: a logical object name ("name" or "repoID:name") resolved on the controller at script preparation into a concrete selector plus ranked fallbacks. Alternative to an inline selector. |
| `params.button` | enum |  | Mouse button to use; defaults to left. The runtime also accepts primary, secondary, auxiliary, and aux aliases case-insensitively. One of: `left`, `right`, `middle`. |
| `params.modifiers` | array |  | Modifier keys held for the click, such as Control, Shift, Alt, Meta, or ControlOrMeta. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_close_window`

Closes a browser window or tab (the current page by default) and switches scope to an open remaining page.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Optional window title, URL substring, or zero-based index to close; empty closes the active page. |
| `params.index` | int |  | Optional zero-based window/tab index to close. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_dblclick`

Double-clicks an element.

Requires one of: `target`, `selector`, `object_ref`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Element locator; target, selector, or object_ref is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `object_ref` | string |  | Object-repository binding: a logical object name ("name" or "repoID:name") resolved on the controller at script preparation into a concrete selector plus ranked fallbacks. Alternative to an inline selector. |
| `params.button` | enum |  | Mouse button to use; defaults to left. The runtime also accepts primary, secondary, auxiliary, and aux aliases case-insensitively. One of: `left`, `right`, `middle`. |
| `params.modifiers` | array |  | Modifier keys held for the double-click, such as Control, Shift, Alt, Meta, or ControlOrMeta. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_download`

Clicks an element and waits for the resulting browser download.

Requires one of: `target`, `selector`, `object_ref`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Element locator; target, selector, or object_ref is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `object_ref` | string |  | Object-repository binding: a logical object name ("name" or "repoID:name") resolved on the controller at script preparation into a concrete selector plus ranked fallbacks. Alternative to an inline selector. |
| `params.url_contains` | string |  | Substring that must appear in the download URL. |
| `params.filename_contains` | string |  | Substring that must appear in the suggested filename. |
| `params.filename_regex` | string |  | Regular expression matched against the suggested filename. |
| `params.timeout_ms` | int |  | Maximum wait in milliseconds; defaults to the action timeout. |
| `params.save_as` | string |  | Full local path to save the downloaded file. |
| `params.save_dir` | string |  | Directory where the download should be saved using the suggested filename. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_drag_and_drop`

Drags an element onto a drop target.

Requires one of: `target`, `selector`, `object_ref`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Element locator; target, selector, or object_ref is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `object_ref` | string |  | Object-repository binding: a logical object name ("name" or "repoID:name") resolved on the controller at script preparation into a concrete selector plus ranked fallbacks. Alternative to an inline selector. |
| `params.target` | string | yes | Drop-target locator. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_evaluate_js`

Evaluates a reviewed JavaScript snippet in the page (subject to the browser review policy).

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | JavaScript source to evaluate. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_fill`

Fills an input, optionally issuing per-character keyboard events.

Requires one of: `target`, `selector`, `object_ref`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Element locator; target, selector, or object_ref is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `object_ref` | string |  | Object-repository binding: a logical object name ("name" or "repoID:name") resolved on the controller at script preparation into a concrete selector plus ranked fallbacks. Alternative to an inline selector. |
| `value` | string |  | Text to enter; empty string clears the field and template variables are expanded. |
| `params.input_mode` | enum |  | fill (default) sets the value; type clears the field (unless params.clear is false) and sends per-character keyboard events. One of: `fill`, `type`. |
| `params.clear` | bool |  | Clear the field before typing when params.input_mode is type; defaults to true. |
| `params.typing_delay_ms` | int |  | Delay between keys in type mode, 0–1000 milliseconds. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_forward`

Navigates the current page to the next browser-history entry.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.wait_until` | enum |  | Navigation readiness point; defaults to Playwright's load event. One of: `load`, `domcontentloaded`, `networkidle`, `commit`. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_handle_dialog`

Handles the next native dialog (alert/confirm/prompt) by accepting or dismissing it.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.action` | enum | yes | How to respond: accept or dismiss (required). One of: `accept`, `dismiss`. |
| `params.dialog_type` | enum |  | Expected dialog kind for documentation/validation. One of: `alert`, `confirm`, `prompt`, `beforeunload`. |
| `params.expected_message` | string |  | If set, the captured dialog message must contain this text. |
| `params.match_mode` | enum |  | Message comparison mode; recorder-origin dialogs default to contains. One of: `exact`, `contains`, `normalized`. |
| `params.prompt_text` | string |  | Text entered into a prompt dialog when accepting. |
| `params.wait_ms` | int |  | How long to wait for the dialog to appear (default 1000; maximum 3600000). |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_hover`

Hovers the pointer over an element.

Requires one of: `target`, `selector`, `object_ref`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Element locator; target, selector, or object_ref is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `object_ref` | string |  | Object-repository binding: a logical object name ("name" or "repoID:name") resolved on the controller at script preparation into a concrete selector plus ranked fallbacks. Alternative to an inline selector. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_long_press`

Long-presses an element (touch input).

Requires one of: `target`, `selector`, `object_ref`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Element locator; target, selector, or object_ref is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `object_ref` | string |  | Object-repository binding: a logical object name ("name" or "repoID:name") resolved on the controller at script preparation into a concrete selector plus ranked fallbacks. Alternative to an inline selector. |
| `params.duration_ms` | int |  | Press duration in milliseconds; must be greater than zero and at most 3600000. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_navigate`

Navigates the page to a URL. A page load the site answers with an HTTP error status (400 or above, such as a bot wall's 403) fails the step, as it does for browser_reload, browser_back and browser_forward, and the steps after it on that page are skipped with the same reason, unless the step asserts its status_code or the script sets config.http.http_errors_as_warnings.

Requires one of: `target`, `selector`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Destination URL; target or selector is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_open_window`

Opens a new browser window or tab and navigates it to a URL.

Requires one of: `target`, `params.url`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Destination URL. |
| `params.url` | string |  | Destination URL alternative to target. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_press_key`

Presses a keyboard key, optionally scoped to an element.

Requires one of: `value`, `params.key`, `params.key_name`, `params.keyName`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `value` | string |  | Key to press; one of value, params.key, or params.key_name is required. |
| `params.key` | string |  | Key name alternative to value. |
| `params.key_name` | string |  | Key name alternative to value. |
| `params.modifiers` | array |  | Modifier keys held for the press, such as Control, Shift, Alt, Meta, or ControlOrMeta. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_reload`

Reloads the current page.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.wait_until` | enum |  | Navigation readiness point; defaults to Playwright's load event. One of: `load`, `domcontentloaded`, `networkidle`, `commit`. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_screenshot`

Captures a screenshot of the current page, or of one element when a locator is set.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `target` | string |  | Element locator alternative to selector; empty captures the full page. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_scroll`

Scrolls the page or a scrollable element by a pixel delta.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Element locator; target, selector, or object_ref is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `object_ref` | string |  | Object-repository binding: a logical object name ("name" or "repoID:name") resolved on the controller at script preparation into a concrete selector plus ranked fallbacks. Alternative to an inline selector. |
| `params.delta_x` | int |  | Horizontal scroll delta in pixels. Positive values scroll right. |
| `params.delta_y` | int |  | Vertical scroll delta in pixels. Positive values scroll down. |
| `params.scroll_x` | int |  | Recorded absolute horizontal scroll position after capture; informational. |
| `params.scroll_y` | int |  | Recorded absolute vertical scroll position after capture; informational. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_select`

Selects one or more options in a select element.

Requires one of: `target`, `selector`, `object_ref`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Element locator; target, selector, or object_ref is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `object_ref` | string |  | Object-repository binding: a logical object name ("name" or "repoID:name") resolved on the controller at script preparation into a concrete selector plus ranked fallbacks. Alternative to an inline selector. |
| `value` | string |  | Single option value or label to select. |
| `params.values` | array |  | Option values or labels to select for a multi-select. |
| `params.option_index` | int |  | Zero-based option index, 0–999999. Cannot be combined with value or values. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_set_files`

Attaches files to a file input element.

Requires one of: `target`, `selector`, `object_ref`

Requires one of: `value`, `params.file`, `params.path`, `params.files`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Element locator; target, selector, or object_ref is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `object_ref` | string |  | Object-repository binding: a logical object name ("name" or "repoID:name") resolved on the controller at script preparation into a concrete selector plus ranked fallbacks. Alternative to an inline selector. |
| `value` | string |  | File path; one of value, params.file, params.path, or params.files is required. |
| `params.file` | string |  | Single file path alternative to value. |
| `params.path` | string |  | Single file path alternative to value. |
| `params.files` | array |  | Multiple file paths. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_set_geolocation`

Sets the replay browser geolocation for subsequent page actions.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.latitude` | float | yes | Latitude in decimal degrees, between -90 and 90. |
| `params.longitude` | float | yes | Longitude in decimal degrees, between -180 and 180. |
| `params.accuracy` | float |  | Non-negative accuracy radius in meters. |
| `params.grant_permission` | bool |  | Grant geolocation permission before setting the location; defaults to true. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_swipe`

Swipes from an element in a direction (touch input).

Requires one of: `target`, `selector`, `object_ref`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Element locator; target, selector, or object_ref is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `object_ref` | string |  | Object-repository binding: a logical object name ("name" or "repoID:name") resolved on the controller at script preparation into a concrete selector plus ranked fallbacks. Alternative to an inline selector. |
| `params.direction` | enum |  | Swipe direction. One of: `left`, `right`, `up`, `down`. |
| `params.distance` | int |  | Swipe distance in pixels; must be greater than zero. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_switch_frame`

Switches the action scope into an iframe.

Requires one of: `selector`, `target`, `params.frame`, `params.frame_selector`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `target` | string |  | Frame locator alternative to selector. |
| `params.frame` | any |  | Frame name or zero-based index. |
| `params.frame_selector` | string |  | Frame element locator. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_switch_window`

Switches the action scope to another window or tab.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Window title, URL, or index to switch to. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_tap`

Taps an element (touch input).

Requires one of: `target`, `selector`, `object_ref`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Element locator; target, selector, or object_ref is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `object_ref` | string |  | Object-repository binding: a logical object name ("name" or "repoID:name") resolved on the controller at script preparation into a concrete selector plus ranked fallbacks. Alternative to an inline selector. |
| `sync` | object |  | Post-step synchronization: {type (network_idle\|dom_stable\|element_visible\|duration\|load\|domcontentloaded), value, timeout_ms, stable_ms}. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_wait`

Waits for a condition, element, or timeout before continuing.

Requires one of: `wait_for`, `selector`, `target`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `wait_for` | object |  | Wait condition: {type, value, timeout_ms}. One of wait_for, selector, or target is required. |
| `selector` | string |  | Inline element locator (CSS/XPath). For a repository-managed object use object_ref instead. |
| `target` | string |  | Element locator alternative to selector. |
| `params.operator` | enum |  | Element-count comparison operator used with params.count; defaults to >= when count is set. One of: `=`, `==`, `===`, `!=`, `!==`, `>`, `>=`, `<`, `<=`. |
| `params.text` | string |  | Required text substring for wait_for.type=element_text; waits for visible matching text in the selected element/frame. |
| `params.count` | int |  | Required element count for count-based waits; zero or greater. |

### `browser_wait_response`

Waits for a browser network response matching URL, method, status, or resource filters.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | URL substring to match. |
| `params.url_contains` | string |  | URL substring to match; target is used when this is empty. |
| `params.url` | string |  | Exact response URL to match. |
| `params.url_regex` | string |  | Regular expression matched against response URL. |
| `params.method` | enum |  | HTTP method filter. One of: `GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD`, `OPTIONS`. |
| `params.status` | int |  | Expected HTTP status code; alias of params.status_code. |
| `params.status_code` | int |  | Expected HTTP status code. |
| `params.resource_type` | string |  | Browser resource type filter, such as xhr, fetch, document, script, or image. |
| `params.timeout_ms` | int |  | Maximum wait in milliseconds; defaults to 10000. |
| `params.include_failed` | bool |  | Also allow failed requests with status_code 0 to satisfy the wait. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_ws_assert`

Asserts that matching WebSocket events have been observed in the replayed browser page.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.url_contains` | string |  | Substring that must appear in the WebSocket URL. |
| `params.direction` | enum |  | Observed event direction. One of: `open`, `sent`, `received`. |
| `params.match` | string |  | Payload match text or regex. |
| `params.match_mode` | enum |  | Payload comparison mode. One of: `contains`, `exact`, `regex`. |
| `params.count` | int |  | Number of matching events required. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

### `browser_ws_wait`

Waits for a WebSocket open event or frame observed in the replayed browser page.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.url_contains` | string |  | Substring that must appear in the WebSocket URL. |
| `params.direction` | enum |  | Observed event direction. One of: `open`, `sent`, `received`. |
| `params.match` | string |  | Payload match text or regex. |
| `params.match_mode` | enum |  | Payload comparison mode. One of: `contains`, `exact`, `regex`. |
| `params.timeout_ms` | int |  | Maximum wait in milliseconds. |
| `params.count` | int |  | Number of matching events required. |
| `capture` | object |  | Evidence capture: {screenshot, full_page, html}. |

## Protocol: database

### `db_begin`

Begins a transaction on the VUser's connection.

Aliases: `database_begin`, `begin`

### `db_commit`

Commits the open transaction.

Aliases: `database_commit`, `commit`

### `db_exec`

Executes a SQL statement without reading rows (DML/DDL).

Aliases: `database_exec`, `exec`, `execute`, `insert`, `update`, `delete`

Requires one of: `target`, `body`, `body_file`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | SQL statement; target or body is required. |
| `body` | string |  | SQL statement alternative to target (useful for multiline SQL). |
| `body_file` | string |  | Local file containing the SQL statement. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `params.args` | array |  | Positional bind arguments; template variables are expanded. |
| `params.max_rows` | int |  | Row cap override; zero or greater. |

### `db_health`

Pings the database connection.

Aliases: `database_health`, `ping`

### `db_procedure`

Calls a stored procedure.

Aliases: `stored_procedure`

Requires one of: `target`, `body`, `body_file`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | SQL statement; target or body is required. |
| `body` | string |  | SQL statement alternative to target (useful for multiline SQL). |
| `body_file` | string |  | Local file containing the SQL statement. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `params.args` | array |  | Positional bind arguments; template variables are expanded. |
| `params.max_rows` | int |  | Row cap override; zero or greater. |

### `db_query`

Runs a SQL query and reads the result rows.

Aliases: `database_query`, `query`, `select`

Requires one of: `target`, `body`, `body_file`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | SQL statement; target or body is required. |
| `body` | string |  | SQL statement alternative to target (useful for multiline SQL). |
| `body_file` | string |  | Local file containing the SQL statement. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `params.args` | array |  | Positional bind arguments; template variables are expanded. |
| `params.max_rows` | int |  | Row cap override; zero or greater. |

### `db_rollback`

Rolls back the open transaction.

Aliases: `database_rollback`, `rollback`

## Protocol: eventhubs

### `eventhubs_consume`

Reads the next event using the configured observer, checkpointed processor or exclusive epoch consumer.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Event hub; falls back to config.eventhubs.event_hub or params.event_hub. |
| `params.event_hub` | string |  | Event hub alternative to target. |
| `params.consumer_group` | string |  | Consumer group; falls back to config.eventhubs.consumer_group ($Default). |
| `params.timeout_ms` | int |  | Receive timeout in milliseconds; falls back to config.eventhubs.timeout_ms. |
| `config.eventhubs.consumer_mode` | string |  | observer (default), processor with durable checkpoints, or exclusive with one fixed partition and explicit owner_level. |
| `config.eventhubs.owner_level` | int |  | Explicit exclusive consumer epoch, 0 through 9007199254740991. A higher epoch takes partition ownership; loss is terminal for this client. Not accepted in observer/processor mode. |
| `config.eventhubs.start_position` | string |  | Probe start position: latest (default, partition tail — for sustained-load observation) or earliest (partition start — required for produce→consume round-trips so the just-produced event is observed). |

### `eventhubs_produce`

Publishes an event to an event hub (the primary ingestion action).

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Event hub; falls back to config.eventhubs.event_hub or params.event_hub. |
| `params.messages` | array |  | String message list sampled as one action; mutually exclusive with body. Maximum 4096 messages and 64 MiB total. |
| `body` | string |  | Event body; template variables are expanded. |
| `body_file` | string |  | Local file containing the event body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `headers` | object |  | Application properties set on the event. |
| `params.event_hub` | string |  | Event hub alternative to target. |
| `params.partition_key` | string |  | Partition key (hash-routes co-located events); falls back to config.eventhubs.partition_key. |
| `params.partition_id` | string |  | Explicit partition id (mutually exclusive with partition_key); falls back to config.eventhubs.partition_id. |

## Protocol: grpc

### `grpc_bidi_stream`

Bidirectional-streaming gRPC call.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Fully-qualified service/method, e.g. pkg.Service/Method. |
| `body` | string |  | Request message as JSON; template variables are expanded. |
| `body_file` | string |  | Local file containing the request message JSON. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `headers` | object |  | Per-call gRPC metadata merged over config.grpc.metadata. |
| `params.timeout_ms` | int |  | Per-call deadline in milliseconds; zero through 3600000. |
| `params.max_messages` | int |  | Cap on streamed messages; zero through 10000. |

### `grpc_client_stream`

Client-streaming gRPC call.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Fully-qualified service/method, e.g. pkg.Service/Method. |
| `body` | string |  | Request message as JSON; template variables are expanded. |
| `body_file` | string |  | Local file containing the request message JSON. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `headers` | object |  | Per-call gRPC metadata merged over config.grpc.metadata. |
| `params.timeout_ms` | int |  | Per-call deadline in milliseconds; zero through 3600000. |
| `params.max_messages` | int |  | Cap on streamed messages; zero through 10000. |

### `grpc_server_stream`

Server-streaming gRPC call; reads until the stream ends or max_messages.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Fully-qualified service/method, e.g. pkg.Service/Method. |
| `body` | string |  | Request message as JSON; template variables are expanded. |
| `body_file` | string |  | Local file containing the request message JSON. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `headers` | object |  | Per-call gRPC metadata merged over config.grpc.metadata. |
| `params.timeout_ms` | int |  | Per-call deadline in milliseconds; zero through 3600000. |
| `params.max_messages` | int |  | Cap on streamed messages; zero through 10000. |

### `grpc_unary`

Unary gRPC call.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Fully-qualified service/method, e.g. pkg.Service/Method. |
| `body` | string |  | Request message as JSON; template variables are expanded. |
| `body_file` | string |  | Local file containing the request message JSON. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `headers` | object |  | Per-call gRPC metadata merged over config.grpc.metadata. |
| `params.timeout_ms` | int |  | Per-call deadline in milliseconds; zero through 3600000. |
| `params.max_messages` | int |  | Cap on streamed messages; zero through 10000. |

## Protocol: http

### `DELETE`

HTTP DELETE request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `GET`

HTTP GET request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `HEAD`

HTTP HEAD request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `OPTIONS`

HTTP OPTIONS request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `PATCH`

HTTP PATCH request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `POST`

HTTP POST request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `PUT`

HTTP PUT request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `http_oauth2_token`

Fetch and cache an OAuth2 access token for later HTTP requests.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.token_url` | string | yes | OAuth2 token endpoint URL. |
| `params.grant_type` | string | yes | Grant type: client_credentials, jwt_bearer, refresh_token, or password. |
| `params.client_id` | string | yes | OAuth2 client ID or Salesforce connected-app consumer key. |
| `params.client_secret` | string |  | OAuth2 client secret when required by the grant; prefer a {{secret.NAME}} template. |
| `params.scope` | string |  | Space-delimited OAuth2 scopes. |
| `params.audience` | string |  | JWT-bearer audience; defaults to the token endpoint origin. |
| `params.issuer` | string |  | JWT-bearer issuer; defaults to client_id. |
| `params.subject` | string |  | JWT-bearer subject, usually the Salesforce integration username. |
| `params.private_key` | string |  | PEM-encoded RSA private key for JWT-bearer assertions; prefer a {{secret.NAME}} template. |
| `params.refresh_token` | string |  | Refresh token for refresh_token grant; prefer a {{secret.NAME}} template. |
| `params.username` | string |  | Resource owner username for password grant; prefer an {{env.NAME}} template. |
| `params.password` | string |  | Resource owner password for password grant; prefer a {{secret.NAME}} template. |
| `params.save_as` | string |  | VUser variable name for the access token; defaults to access_token. |

### `http_sequence`

Composite HTTP step with sequential execution by default or bounded concurrent requests sharing one VUser session.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.requests` | array | yes | Child HTTP requests with full action fields. At least one required; concurrent mode permits at most 256. Concurrent children are prepared in source order, joined, then publish extractions in source order. A concurrent group whose every child sets metadata.source_request_transaction records one transaction per child under that name, timed by the child's request and passing when it succeeds, instead of the group's aggregate transaction; each counts toward a transaction goal. Naming only some children is rejected. |
| `params.execution_mode` | enum |  | Sequential when absent. Concurrent requests share the parent HTTP session; debugger pause and step occur at the group boundary. One of: `sequential`, `concurrent`. |
| `params.max_concurrency` | int |  | Integer 1..16. Concurrent default is min(8, child count). Concurrent preparation is bounded to 16 MiB of source and prepared surfaces and 64 MiB of work. Duplicate extractor names and nonzero child think time are rejected before traffic. |

### `llm_request`

Execute an LLM inference request (streaming SSE/NDJSON or non-streaming JSON) with TTFT, TPOT, ITL, token accounting, and quality checks.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Inference endpoint path or absolute URL (e.g. /v1/chat/completions); relative paths resolve against config.base_url. |
| `method` | string |  | Explicit HTTP method override; defaults to POST. |
| `http_version` | enum |  | Request transport policy. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Request headers map merged over config.http.default_headers. |
| `header_list` | array |  | Ordered logical header occurrences. |
| `body` | string |  | Explicit request body; when omitted, the payload is synthesized from params (model, prompt, system, messages, max_tokens, temperature, stream, extra_body) according to params.dialect. |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped. One of: `json`. |
| `params.dialect` | enum |  | LLM wire dialect: openai_chat (default), openai_completions, openai_responses (OpenAI and Azure Responses API), azure_openai, tgi, ollama, triton, vercel_ai, langserve, raw_text, or custom. One of: `openai_chat`, `openai_completions`, `openai_responses`, `azure_openai`, `tgi`, `ollama`, `triton`, `vercel_ai`, `langserve`, `raw_text`, `custom`. |
| `params.llm_dialect` | enum |  | Alias for params.dialect. One of: `openai_chat`, `openai_completions`, `openai_responses`, `azure_openai`, `tgi`, `ollama`, `triton`, `vercel_ai`, `langserve`, `raw_text`, `custom`. |
| `params.stream_profile` | any |  | Stream parser profile override when streaming from an application or gateway (dialect preset name or custom {preset, delta_path, finish_path, usage_path} object). |
| `params.model` | string |  | Model or deployment identifier sent in the synthesized payload and recorded in LLM telemetry. |
| `params.prompt` | string |  | User prompt text used to synthesize the request payload when body and params.messages are omitted. |
| `params.system` | string |  | Optional system prompt prepended to the synthesized chat messages. |
| `params.system_prompt` | string |  | Alias for params.system. |
| `params.messages` | any |  | Chat messages array ([{role, content}]) or a JSON-encoded array string. |
| `params.max_tokens` | int |  | Maximum output tokens requested from the model (mapped to max_tokens, max_new_tokens for TGI, or options.num_predict for Ollama). |
| `params.temperature` | float |  | Sampling temperature (0..2). |
| `params.top_p` | float |  | Nucleus sampling probability (0..1). |
| `params.seed` | int |  | Deterministic sampling seed. |
| `params.stop` | any |  | Stop sequence string or array of strings. |
| `params.ignore_eos` | bool |  | Request the inference engine to ignore EOS tokens and generate up to max_tokens. |
| `params.stream` | bool |  | Stream response tokens over SSE or NDJSON (defaults to true for llm_request). |
| `params.stream_mode` | enum |  | Optional streaming transport mode override (sse, ndjson, or none). One of: `sse`, `ndjson`, `none`. |
| `params.include_usage` | bool |  | Include stream_options.include_usage=true on OpenAI/Azure streaming requests (defaults to true). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (defaults to 300000ms). |
| `params.max_events` | int |  | Maximum number of streamed chunks to read before closing the stream. |
| `params.max_body_bytes` | int |  | Maximum total bytes read from the stream. |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading a stream cleanly when a chunk payload matches this exact string (defaults to [DONE] for OpenAI/Azure dialects). |
| `params.require_stop_event` | bool |  | Fail with stream_truncated or stream_timeout if the stream ends before the stop sentinel. |
| `params.extra_body` | object |  | Additional top-level JSON fields merged into the synthesized request body. |
| `params.response_format` | object |  | Explicit response_format object (e.g. {type: "json_object"}). |
| `params.json_schema` | any |  | JSON schema object or string validated against the assistant output; fails with schema_failed on mismatch. |
| `params.golden_prompt_id` | string |  | Optional golden prompt identifier recorded in LLM telemetry for output-drift tracking. |
| `params.allow_empty_output` | bool |  | Permit responses with zero output tokens and zero tool calls without failing as empty_output. |
| `params.fail_on_truncation` | bool |  | Fail the action when finish_reason indicates output length truncation (length / max_tokens / model_length). |
| `params.save_text_as` | string |  | VUser variable name to store the reassembled assistant response text (up to 16 KiB). |
| `params.save_as` | string |  | Alias for params.save_text_as. |
| `params.save_assistant_text` | string |  | Alias for params.save_text_as. |
| `params.save_response_as` | string |  | Alias for params.save_text_as. |
| `params.save_finish_reason_var` | string |  | VUser variable name to store the model finish_reason. |
| `params.save_finish_reason_as` | string |  | Alias for params.save_finish_reason_var. |
| `params.save_tool_calls_var` | string |  | VUser variable name to store serialized tool_calls JSON. |
| `params.save_tool_calls_as` | string |  | Alias for params.save_tool_calls_var. |
| `params.conversation` | any |  | Enable multi-turn conversation history accumulation (boolean true or object with history_var, max_turns, max_history_tokens, max_history_bytes, truncation_strategy, and system). |
| `params.conversation_var` | string |  | VUser variable name holding multi-turn chat history JSON array; automatically appends user prompt and assistant response each turn. |
| `params.history_var` | string |  | Alias for params.conversation_var. |
| `params.max_turns` | int |  | Maximum user+assistant turn pairs retained in params.conversation_var before sliding-window eviction (preserves system message). |
| `params.max_history_turns` | int |  | Alias for params.max_turns. |
| `params.max_history_tokens` | int |  | Maximum estimated tokens retained in params.conversation_var before evicting oldest non-system turns. |
| `params.max_context_tokens` | int |  | Alias for params.max_history_tokens. |
| `params.max_history_bytes` | int |  | Maximum serialized byte size of params.conversation_var (defaults to 64 KiB, hard cap 64 KiB). |
| `params.truncation_strategy` | enum |  | Multi-turn conversation truncation strategy (sliding_window or drop_oldest). One of: `sliding_window`, `drop_oldest`. |
| `params.content_encoding` | enum |  | Compress the request body on the wire (gzip or deflate). One of: `gzip`, `deflate`. |
| `params` | object |  | LLM request parameters. |

### `ws_close`

Closes the WebSocket connection.

Protocols: websocket, http

### `ws_connect`

Opens the WebSocket connection.

Protocols: websocket, http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | WebSocket URL (ws:// or wss://); relative paths resolve against config.base_url. In an HTTP script the handshake shares the script's cookie jar and TLS settings, so a socket opened after an HTTP login carries the session cookie. |
| `headers` | object |  | Handshake request headers. |

### `ws_dispatch`

Waits until the next callback interval and dispatches queued messages serially.

Protocols: websocket, http

### `ws_on_message`

Registers serial per-VUser message callbacks for the current connection; reconnect requires registration again.

Protocols: websocket, http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `control` | object | yes | control.steps executes for each queued message; var.ws_message and var.ws_message_type contain the event. |

### `ws_ping`

Sends a ping control frame.

Protocols: websocket, http

### `ws_receive`

Waits for the next inbound message.

Protocols: websocket, http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.timeout_ms` | int |  | Receive timeout in milliseconds; zero through 3600000. |

### `ws_send`

Sends a message over the open connection.

Protocols: websocket, http

Requires one of: `body`, `body_file`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `body` | string |  | Message payload; template variables are expanded. |
| `body_file` | string |  | Local file containing the message payload. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `params.type` | enum |  | Message frame type; defaults to text. One of: `text`, `binary`. |

## Protocol: java_http

### `DELETE`

HTTP DELETE request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `GET`

HTTP GET request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `HEAD`

HTTP HEAD request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `OPTIONS`

HTTP OPTIONS request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `PATCH`

HTTP PATCH request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `POST`

HTTP POST request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `PUT`

HTTP PUT request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

## Protocol: java_vuser

### `java_vuser_run`

Runs a LoadRunner Java Vuser lifecycle through the governed JVM sidecar runner.

Execution posture: `external_runner_required` — Authorable and importable, but execution requires an approved draft and a compatible governed JVM sidecar runner.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Java class name to load, usually Actions. |
| `params.method` | enum |  | Source lifecycle method name or legacy full lifecycle sequence to invoke. One of: `init`, `vuser_init`, `initialize`, `action`, `run`, `end`, `vuser_end`, `teardown`, `full_lifecycle`. |
| `params.source_archive_ref` | string |  | Preserved source archive or authoring artifact reference. |
| `params.timeout_ms` | int |  | Per-run timeout in milliseconds (maximum 3600000); falls back to config.java_vuser.action_timeout_ms. |
| `params.runner_requirement` | string |  | Governance gate required before execution, usually java_vuser_jvm_runner. |
| `params.event_contract` | string |  | Runner event stream contract expected from the sidecar shim. |
| `params.shim_event_types` | array |  | Event type names emitted as JSON lines by the lrapi.lr sidecar shim under the declared event contract. |
| `params.lr_parameters` | object |  | Initial LoadRunner parameter values exposed to lrapi.lr.eval_string as {Name}. |

## Protocol: jms

### `jms_ack`

Acknowledges consumed messages in mock mode. Real adapters reject generic JMS settlement; use provider-specific settlement where available.

### `jms_browse`

Browses a queue non-destructively (JMS QueueBrowser); messages are not consumed.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Queue to browse; falls back to config.jms.destination. |
| `params.destination` | string |  | Queue alternative to target; falls back to config.jms.destination. |
| `params.destination_type` | enum |  | Destination kind; falls back to config.jms.destination_type. One of: `queue`, `topic`. |
| `params.subscription` | string |  | Topic subscription name to browse (required when browsing a topic). |
| `params.selector` | string |  | JMS message selector (SQL-92 subset) restricting which messages are browsed. |
| `params.max` | int |  | Maximum messages to browse (default 10). |
| `params.timeout_ms` | int |  | Browse timeout in milliseconds; falls back to config.jms.timeout_ms. |

### `jms_cancel_scheduled`

Cancels scheduled (future-enqueue) Azure Service Bus messages by sequence number. Requires jms_servicebus_real.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Destination the messages were scheduled to; falls back to config.jms.destination. |
| `params.destination` | string |  | Scheduled-message destination alternative to target; falls back to config.jms.destination. |
| `params.sequence_numbers` | any | yes | Positive scheduled sequence numbers to cancel (array, one number, or comma-separated string; values come from jms_scheduled_sequence). |
| `params.timeout_ms` | int |  | Cancellation timeout in milliseconds; falls back to config.jms.timeout_ms. |

### `jms_commit`

Commits the transacted mock session. Real adapters reject generic JMS transaction actions.

### `jms_consume`

Consumes the next message from a queue or topic.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Source queue/topic; falls back to config.jms.destination. |
| `params.destination` | string |  | Source alternative to target; falls back to config.jms.destination. |
| `params.destination_type` | enum |  | Destination kind; falls back to config.jms.destination_type. One of: `queue`, `topic`. |
| `params.subscription` | string |  | Topic subscription name (also the Azure Service Bus topic subscription); falls back to config.jms.subscription. Required to consume from a topic. |
| `params.subscription_mode` | enum |  | Topic subscription mode. A subscription is identified by name: multiple consumers using the same subscription name compete for its messages (shared), while distinct names each get their own copy (fan-out). durable persists the named subscription on Solace/AMQP; non_durable/shared do not. Service Bus subscriptions are natively durable. One of: `non_durable`, `durable`, `shared`. |
| `params.timeout_ms` | int |  | Consume timeout in milliseconds; falls back to config.jms.timeout_ms. |
| `params.dead_letter` | bool |  | Consume from / classify the dead-letter destination. |
| `params.sub_queue` | enum |  | Azure Service Bus sub-queue to receive from (requires jms_servicebus_real). One of: `none`, `dead_letter`, `transfer_dead_letter`. |
| `params.peek_lock` | bool |  | Azure Service Bus: defer settlement instead of auto-completing, returning a settlement_token for a later jms_settle (requires jms_servicebus_real). |
| `params.session_token` | string |  | Token from jms_session_accept used to consume through an accepted Azure Service Bus session (requires jms_servicebus_real). |
| `params.selector` | string |  | JMS message selector (SQL-92 subset over headers/properties) — only matching messages are consumed. Supported by Solace/AMQP and the mock; Azure Service Bus uses subscription rules instead. |

### `jms_publish`

Publishes a message to a queue or topic.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Destination queue/topic; falls back to config.jms.destination. |
| `body` | string |  | Message payload; template variables are expanded. |
| `body_file` | string |  | Local file containing the message payload. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `headers` | object |  | Message properties/headers. |
| `params.destination` | string |  | Destination alternative to target; falls back to config.jms.destination. |
| `params.destination_type` | enum |  | Destination kind; falls back to config.jms.destination_type. One of: `queue`, `topic`. |
| `params.correlation_id` | string |  | Correlation ID set on the outgoing message. |
| `params.dead_letter` | bool |  | Marks this action as targeting a dead-letter destination (drives dead-letter classification). |
| `params.message_id` | string |  | Explicit message ID (Service Bus duplicate detection uses it); defaults to a generated UUID. |
| `params.session_id` | string |  | Azure Service Bus session ID for session-enabled entities; requires the real Service Bus adapter. |
| `params.partition_key` | string |  | Azure Service Bus partition key (co-locates messages on one partition); requires the real Service Bus adapter. |
| `params.scheduled_enqueue_ms` | int |  | Azure Service Bus scheduled enqueue delay in milliseconds; requires the real Service Bus adapter, which holds the message until then. |
| `params.time_to_live_ms` | int |  | Message time-to-live in milliseconds before the broker expires it. |
| `params.message_type` | enum |  | JMS message type. map/stream read params.map_body/params.stream_body; text/bytes/object use body. One of: `text`, `bytes`, `map`, `stream`, `object`. |
| `params.map_body` | object |  | Named values for a MapMessage (message_type=map); JSON-encoded into the body for replay. |
| `params.stream_body` | array |  | Ordered values for a StreamMessage (message_type=stream); JSON-encoded into the body for replay. |
| `params.delivery_mode` | enum |  | Per-message delivery mode; falls back to config.jms.delivery_mode. Applied by the AMQP/Solace adapter. One of: `persistent`, `non_persistent`. |
| `params.priority` | int |  | JMS message priority 0-9; applied by the AMQP/Solace adapter (Azure Service Bus carries it as a JMSPriority property but does not honor priority ordering). |

### `jms_receive_deferred`

Receives previously deferred Azure Service Bus messages by sequence number (peek-locked). Requires jms_servicebus_real.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Source queue/topic; falls back to config.jms.destination. |
| `params.destination` | string |  | Source queue/topic alternative to target; falls back to config.jms.destination. |
| `params.destination_type` | enum |  | Source destination kind; falls back to config.jms.destination_type. One of: `queue`, `topic`. |
| `params.subscription` | string |  | Topic subscription when receiving deferred messages from a topic. |
| `params.sequence_numbers` | any | yes | Positive sequence numbers to fetch (array of numbers, one number, or a comma-separated string). |
| `params.timeout_ms` | int |  | Receive timeout in milliseconds. |

### `jms_renew_lock`

Renews the broker lock on a peek-locked Azure Service Bus message. Requires jms_servicebus_real.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.settlement_token` | string | yes | Token from a peek_lock jms_consume identifying the in-flight message. |
| `params.timeout_ms` | int |  | Lock-renewal timeout in milliseconds; falls back to config.jms.timeout_ms. |

### `jms_request_reply`

Sends a request message and waits for the correlated reply.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Request destination; falls back to config.jms.destination. |
| `body` | string |  | Request payload; template variables are expanded. |
| `body_file` | string |  | Local file containing the request payload. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `headers` | object |  | Request message properties/headers. |
| `params.reply_to` | string |  | Reply destination; required unless config.jms.reply_to is set. |
| `params.subscription` | string |  | Azure Service Bus topic subscription for consuming replies from a topic; falls back to config.jms.subscription. |
| `params.timeout_ms` | int |  | Reply timeout in milliseconds. |
| `params.destination` | string |  | Request destination alternative to target; falls back to config.jms.destination. |
| `params.destination_type` | enum |  | Destination kind; falls back to config.jms.destination_type. One of: `queue`, `topic`. |
| `params.correlation_id` | string |  | Correlation ID for matching the reply; defaults to the request message ID. |
| `params.dead_letter` | bool |  | Marks the request destination as a dead-letter destination for dependency classification. |
| `params.message_id` | string |  | Explicit request message ID; defaults to a generated UUID. |
| `params.session_id` | string |  | Azure Service Bus session ID for a session-enabled request entity; requires the real Service Bus adapter. |
| `params.partition_key` | string |  | Azure Service Bus partition key for the request message; requires the real Service Bus adapter. |
| `params.scheduled_enqueue_ms` | int |  | Azure Service Bus scheduled enqueue delay for the request message; requires the real Service Bus adapter. |
| `params.time_to_live_ms` | int |  | Request message time-to-live in milliseconds. |
| `params.message_type` | enum |  | JMS message type of the request. map/stream read params.map_body/params.stream_body; text/bytes/object use body. One of: `text`, `bytes`, `map`, `stream`, `object`. |
| `params.map_body` | object |  | Named values for a MapMessage request (message_type=map); JSON-encoded into the body for replay. |
| `params.stream_body` | array |  | Ordered values for a StreamMessage request (message_type=stream); JSON-encoded into the body for replay. |
| `params.delivery_mode` | enum |  | Per-message delivery mode of the request; falls back to config.jms.delivery_mode. One of: `persistent`, `non_persistent`. |
| `params.priority` | int |  | JMS message priority 0-9 of the request; applied by the AMQP/Solace adapter. |

### `jms_rollback`

Rolls back and requeues the transacted mock session. Real adapters reject generic JMS transaction actions.

### `jms_session_accept`

Accepts an Azure Service Bus session (specific or next available), returning a session token. Requires jms_servicebus_real.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Session-enabled queue/topic; falls back to config.jms.destination. |
| `params.destination` | string |  | Session-enabled queue/topic alternative to target; falls back to config.jms.destination. |
| `params.destination_type` | enum |  | Destination kind; falls back to config.jms.destination_type. One of: `queue`, `topic`. |
| `params.session_id` | string |  | Specific session id to accept; empty accepts the next available session. |
| `params.subscription` | string |  | Topic subscription when the destination is a topic. |
| `params.timeout_ms` | int |  | Session-accept timeout in milliseconds; falls back to config.jms.timeout_ms. |

### `jms_session_close`

Closes an accepted Azure Service Bus session and releases its receiver. Requires jms_servicebus_real.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.session_token` | string | yes | Token from jms_session_accept. |
| `params.timeout_ms` | int |  | Session-close timeout in milliseconds; falls back to config.jms.timeout_ms. |

### `jms_session_state`

Gets or sets the session state for an accepted Azure Service Bus session. Requires jms_servicebus_real.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.session_token` | string | yes | Token from jms_session_accept. |
| `params.session_state` | string |  | When set, stores this as the session state; when absent, the current state is read into the jms_session_state extraction. |
| `params.timeout_ms` | int |  | Session-state operation timeout in milliseconds; falls back to config.jms.timeout_ms. |

### `jms_settle`

Settles a peek-locked Azure Service Bus message (complete/abandon/dead-letter/defer). Requires jms_servicebus_real.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.settlement_token` | string | yes | Token from a peek_lock jms_consume identifying the in-flight message. |
| `params.disposition` | enum |  | How to settle the message (default complete). One of: `complete`, `abandon`, `dead_letter`, `defer`. |
| `params.dead_letter_reason` | string |  | Reason recorded when disposition=dead_letter. |
| `params.dead_letter_description` | string |  | Description recorded when disposition=dead_letter. |
| `params.timeout_ms` | int |  | Settlement operation timeout in milliseconds; falls back to config.jms.timeout_ms. |

## Protocol: kafka

### `kafka_abort_transaction`

Aborts the open producer transaction, discarding buffered records.

### `kafka_begin_transaction`

Begins a transaction (requires config.kafka.transactional_id). consumer_transactions also commits consumed offsets atomically and aborts on ownership loss.

### `kafka_commit`

Commits consumer group offsets.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.consumer_group` | string |  | Consumer group identity; falls back to config.kafka.consumer_group. In real mode an explicit identity must match the configured group. |

### `kafka_commit_transaction`

Commits the open producer transaction, making buffered records atomically visible (EOS).

### `kafka_consume`

Consumes the next record from a topic.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Topic; falls back to config.kafka.topic or params.topic. |
| `params.topic` | string |  | Topic alternative to target. |
| `params.consumer_group` | string |  | Consumer group override; falls back to config.kafka.consumer_group. |
| `params.timeout_ms` | int |  | Consume timeout in milliseconds; falls back to config.kafka.timeout_ms. |

### `kafka_produce`

Produces a record to a topic.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Topic; falls back to config.kafka.topic or params.topic. |
| `body` | string |  | Record value; template variables are expanded. |
| `body_file` | string |  | Local file containing the record value. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `headers` | object |  | Record headers. |
| `params.topic` | string |  | Topic alternative to target. |
| `params.key` | string |  | Record key (drives key-hash partitioning). |
| `params.partition` | int |  | Explicit partition (with partition_strategy: explicit). |
| `params.correlation_id` | string |  | Explicit record correlation ID; when omitted kafka_request_reply generates one. |

### `kafka_request_reply`

Produces a request record and waits for the correlated reply record.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Request topic; falls back to config.kafka.topic or params.topic. |
| `body` | string |  | Request record value. |
| `body_file` | string |  | Local file containing the request record value. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `params.reply_to` | string | yes | Reply topic. |
| `params.correlation_id` | string |  | Explicit request correlation ID; generated automatically when omitted. |
| `params.timeout_ms` | int |  | Reply timeout in milliseconds. |

### `kafka_seek`

Repositions the consumer cursor. The real adapter requires a configured group and previously polled owned partitions; earliest/latest respect isolation.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.consumer_group` | string |  | Consumer group override; falls back to config.kafka.consumer_group. |
| `params.offset` | any |  | Target offset: a number, "earliest", or "latest". |
| `params.partition` | int |  | Reserved: not yet honored at runtime — seek repositions the whole (topic, group) cursor, not a single partition. |

## Protocol: network

### `dns_query`

Resolves a DNS record.

Aliases: `dns_lookup`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Hostname to resolve. |
| `params.record_type` | enum |  | DNS record type; defaults to A. One of: `A`, `AAAA`, `CNAME`, `MX`, `NS`, `TXT`. |

### `ftp_command`

Issues an FTP command on the configured connection.

Requires one of: `target`, `value`, `body`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Command or recipient; one of target, value, or body is required. |
| `value` | string |  | Command argument alternative to target. |
| `body` | string |  | Message body alternative to target. |

### `ftp_login`

Logs in to the configured FTP server.

Requires one of: `target`, `value`, `body`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Command or recipient; one of target, value, or body is required. |
| `value` | string |  | Command argument alternative to target. |
| `body` | string |  | Message body alternative to target. |

### `ftp_noop`

Sends an FTP NOOP keep-alive.

Requires one of: `target`, `value`, `body`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Command or recipient; one of target, value, or body is required. |
| `value` | string |  | Command argument alternative to target. |
| `body` | string |  | Message body alternative to target. |

### `imap_command`

Issues an IMAP command on the configured connection.

Requires one of: `target`, `value`, `body`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Command or recipient; one of target, value, or body is required. |
| `value` | string |  | Command argument alternative to target. |
| `body` | string |  | Message body alternative to target. |

### `ldap_bind`

Binds to the configured LDAP server.

### `ldap_search`

Runs an LDAP search.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Search base DN. |
| `value` | string |  | Search filter. |
| `params.max_entries` | int |  | Result cap; zero or greater. |

### `network_health`

Verifies the configured network endpoint is reachable.

### `pop3_command`

Issues a POP3 command on the configured connection.

Requires one of: `target`, `value`, `body`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Command or recipient; one of target, value, or body is required. |
| `value` | string |  | Command argument alternative to target. |
| `body` | string |  | Message body alternative to target. |

### `smtp_send`

Sends an email through the configured SMTP server.

Requires one of: `target`, `value`, `body`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Command or recipient; one of target, value, or body is required. |
| `value` | string |  | Command argument alternative to target. |
| `body` | string |  | Message body alternative to target. |

### `tcp_request`

Sends bytes over a TCP connection and optionally reads a response.

Aliases: `tcp_send`, `winsock_tcp`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Destination address host:port; defaults to the configured endpoint when set. |
| `body` | string |  | Bytes to send; template variables are expanded. |
| `params.read_bytes` | int |  | Bytes to read back; 0 through 1048576. |
| `params.timeout_ms` | int |  | Socket timeout in milliseconds; zero or greater. |

### `udp_request`

Sends a UDP datagram and optionally reads a response.

Aliases: `udp_send`, `winsock_udp`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Destination address host:port; defaults to the configured endpoint when set. |
| `body` | string |  | Bytes to send; template variables are expanded. |
| `params.read_bytes` | int |  | Bytes to read back; 0 through 1048576. |
| `params.timeout_ms` | int |  | Socket timeout in milliseconds; zero or greater. |

## Protocol: sap_gui

### `sapgui_call`

Preserves a raw SAP GUI scripting call for review-gated replay.

Execution posture: `external_runner_required` — Authorable and importable, but not executable in the bundled runtime. Launch requires a qualified Windows SAP GUI runner, which is not shipped with APEX Load.

Requires one of: `target`, `params.method`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Control ID or raw receiver path. |
| `params.method` | string |  | Raw SAP GUI scripting method/property. |
| `params.args` | array |  | Raw argument list. |

### `sapgui_connect`

Connects to a SAP GUI application server or connection entry.

Execution posture: `external_runner_required` — Authorable and importable, but not executable in the bundled runtime. Launch requires a qualified Windows SAP GUI runner, which is not shipped with APEX Load.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Connection string or SAP GUI connection entry. |
| `params.system` | string |  | Optional SAP system identifier. |

### `sapgui_grid`

Executes a SAP GUI grid operation.

Execution posture: `external_runner_required` — Authorable and importable, but not executable in the bundled runtime. Launch requires a qualified Windows SAP GUI runner, which is not shipped with APEX Load.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Full SAP GUI control ID. |
| `value` | string |  | Operation value, when applicable. |
| `params.method` | enum |  | Typed operation. One of: `select_row`, `select_cell`, `double_click_cell`, `press_toolbar_button`, `set_cell`, `sort`, `filter`. |
| `params.row` | int |  | Row index. |
| `params.column` | string |  | Column name or ID. |

### `sapgui_logon`

Logs on to a SAP GUI session.

Execution posture: `external_runner_required` — Authorable and importable, but not executable in the bundled runtime. Launch requires a qualified Windows SAP GUI runner, which is not shipped with APEX Load.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.client` | string |  | SAP client number. |
| `params.user` | string |  | Recorded username or template. |
| `params.password` | string |  | Password secret template or retained imported value. |
| `params.language` | string |  | SAP logon language. |

### `sapgui_press`

Presses a button or sends a virtual key.

Execution posture: `external_runner_required` — Authorable and importable, but not executable in the bundled runtime. Launch requires a qualified Windows SAP GUI runner, which is not shipped with APEX Load.

Requires one of: `target`, `params.vkey`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Button/control ID when pressing a control. |
| `params.vkey` | int |  | SAP GUI virtual key code. |
| `params.description` | string |  | Recorded control description. |

### `sapgui_select`

Selects an item by text, index, or ID.

Execution posture: `external_runner_required` — Authorable and importable, but not executable in the bundled runtime. Launch requires a qualified Windows SAP GUI runner, which is not shipped with APEX Load.

Requires one of: `value`, `params.text`, `params.index`, `params.id`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Full SAP GUI control ID. |
| `value` | string |  | Selected text/value. |
| `params.text` | string |  | Selected text. |
| `params.index` | int |  | Selected zero-based index. |
| `params.id` | string |  | Selected SAP item ID. |

### `sapgui_set`

Sets a value on a SAP GUI control.

Execution posture: `external_runner_required` — Authorable and importable, but not executable in the bundled runtime. Launch requires a qualified Windows SAP GUI runner, which is not shipped with APEX Load.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Full SAP GUI control ID. |
| `value` | string | yes | Value to set. |
| `params.control` | enum |  | Recorded control family. One of: `text`, `combo`, `checkbox`, `radio`, `button`, `grid`, `table`, `tree`, `menu`, `shell`, `unknown`. |
| `params.description` | string |  | Recorded control description. |

### `sapgui_sync`

Waits for SAP GUI status, screen change, or session-idle synchronization.

Execution posture: `external_runner_required` — Authorable and importable, but not executable in the bundled runtime. Launch requires a qualified Windows SAP GUI runner, which is not shipped with APEX Load.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string |  | Optional control/status target. |
| `params.wait_for` | enum |  | Synchronization mode. One of: `status_bar`, `screen_change`, `session_idle`. |
| `params.timeout_ms` | int |  | Timeout in milliseconds. |

### `sapgui_table`

Executes a SAP GUI table operation.

Execution posture: `external_runner_required` — Authorable and importable, but not executable in the bundled runtime. Launch requires a qualified Windows SAP GUI runner, which is not shipped with APEX Load.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Full SAP GUI control ID. |
| `value` | string |  | Operation value, when applicable. |
| `params.method` | enum |  | Typed operation. One of: `select_row`, `set_cell`, `get_cell`, `press_cell`, `scroll`. |
| `params.row` | int |  | Row index. |
| `params.column` | string |  | Column name or ID. |

### `sapgui_tree`

Executes a SAP GUI tree operation.

Execution posture: `external_runner_required` — Authorable and importable, but not executable in the bundled runtime. Launch requires a qualified Windows SAP GUI runner, which is not shipped with APEX Load.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Full SAP GUI control ID. |
| `value` | string |  | Operation value, when applicable. |
| `params.method` | enum |  | Typed operation. One of: `select_node`, `expand_node`, `collapse_node`, `double_click_node`. |
| `params.row` | int |  | Row index. |
| `params.column` | string |  | Column name or ID. |

### `sapgui_verify`

Verifies a SAP GUI control value or status text.

Execution posture: `external_runner_required` — Authorable and importable, but not executable in the bundled runtime. Launch requires a qualified Windows SAP GUI runner, which is not shipped with APEX Load.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Control or status bar ID. |
| `value` | string | yes | Expected value/text. |
| `params.method` | enum |  | Comparison method. One of: `equals`, `contains`, `matches`. |

### `sapgui_window`

Activates, maximizes, resizes, or closes a SAP GUI window.

Execution posture: `external_runner_required` — Authorable and importable, but not executable in the bundled runtime. Launch requires a qualified Windows SAP GUI runner, which is not shipped with APEX Load.

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Window ID such as wnd[0]. |
| `params.method` | enum |  | Window operation. One of: `activate`, `maximize`, `resize`, `close`. |

## Protocol: soap

### `DELETE`

HTTP DELETE request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `GET`

HTTP GET request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `HEAD`

HTTP HEAD request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `OPTIONS`

HTTP OPTIONS request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `PATCH`

HTTP PATCH request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `POST`

HTTP POST request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

### `PUT`

HTTP PUT request.

Protocols: http, soap, java_http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | Request path or absolute URL; relative paths resolve against config.base_url. Not used by an HTML-mode step (params.html_step). |
| `method` | string |  | Explicit HTTP method override; defaults to the action type. |
| `http_version` | enum |  | Request transport policy. Omission inherits config.http.version; auto negotiates, 1.1 requires HTTP/1.1, and 2 requires HTTP/2 (TLS or prior-knowledge h2c) without fallback. auto+h3 starts on TCP and upgrades to a same-host HTTP/3 alternative the origin advertises; 3 requires HTTP/3 over QUIC from the first request, needs an https URL, and has no fallback. The HTTP/3 policies save on every installation but run only where HTTP/3 execution is enabled. Null and empty strings are invalid. One of: `auto`, `1.1`, `2`, `auto+h3`, `3`. |
| `headers` | object |  | Legacy single-value compatibility map merged over config.http.default_headers. Names must be unique case-insensitively; when header_list contains the same name, header_list is authoritative. |
| `header_list` | array |  | Ordered logical header occurrences. The DSL retains casing, order, and ordinary duplicates; the HTTP transport may normalize casing/order or combine protocol-compatible values. Transport-owned, connection-specific, or duplicate singleton headers that cannot preserve semantics must be omitted behind a durable import review gate. |
| `body` | string |  | Request body; template variables are expanded. |
| `body_file` | string |  | Local file containing the request body. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `body_encoding` | string |  | Body wire encoding: base64 for binary payloads; windows-1252 or utf-16le (no byte-order mark) for strict text encoding after interpolation, where unrepresentable characters fail; or c_escaped for text whose C escapes (`\xNN`, octal, `\\`, `\n`) name raw bytes, decoded after interpolation with template values sent verbatim (LoadRunner BodyBinary). |
| `body_template_encoding` | enum |  | Template value encoding for body: when set to json, template occurrences inside JSON string literals are JSON-escaped (quotes, newlines, backslashes, control characters) and unquoted occurrences must resolve to valid standalone JSON values. One of: `json`. |
| `body_multipart` | object |  | multipart/form-data body built at replay with a fresh boundary, replacing body: {parts: [{name, value?, value_encoding? (base64 for a literal binary value; windows-1252 to send the expanded text as Windows-1252 bytes, where unrepresentable characters fail), filename? (makes the part a file upload), content_type?, headers?}]}. Names, values, filenames and headers expand templates; a file part's value is usually {{file.NAME}}, the content of a file data source. Replay sets the request's Content-Type to multipart/form-data with the new boundary; a file part without content_type is sent as application/octet-stream. HTTP request steps and http_sequence children. |
| `params.html_step` | object |  | HTML-mode step (LoadRunner web_link, web_image, web_submit_form, web_image_check) resolved against the page this virtual user last loaded, instead of target: {kind: link (text), image (alt and/or src; follows the enclosing link, the single area of its image map, or submits the form of an input image), image_check (passes when the page has the image; no request), or form (fields and hidden [{name, value}], optional action and submit [{name, value}]); ordinal (1-based), case_insensitive}. Forms are chosen by VuGen's order: every scripted field present, then action, then ordinal; the submission is the page's successful controls in document order with scripted values overriding by name, hidden values filling names the page lacks, and the form's method and encoding. The page URL becomes the Referer. A step that matches nothing fails with html_link_not_found, html_image_not_found or html_form_not_found. Steps inside frames are not supported yet. |
| `params.html_mode` | bool |  | LoadRunner Mode=: false (Mode=HTTP) replays the step without parsing its page, so no resources are discovered from it and it does not become the page context for HTML-mode steps; absent or true (Mode=HTML) does both. |
| `params.resource_step` | bool |  | LoadRunner Resource=1: the step is a resource. An HTTP error or transport failure becomes the warning resource_step_failed unless config.http.fail_noncritical_resources is on (a timeout also fails when resource_timeout_as_warning is explicitly off), and the step never becomes the page context. |
| `params.resources` | array |  | Explicit resource GETs belonging to this request: {url, referer?}. Maximum 256; relative URLs use the final response URL. Included in parent timing, cache, and verification. |
| `params.content_encoding` | enum |  | Compress the body on the wire and label it with Content-Encoding (replacing one the step sets): gzip, or deflate (zlib), as LoadRunner's ContentEncoding does. Snapshots and correlation evidence keep the readable body. One of: `gzip`, `deflate`. |
| `params.stream` | bool |  | Read response as a token/event stream (Server-Sent Events text/event-stream or NDJSON application/x-ndjson). |
| `params.stream_timeout_ms` | int |  | Maximum duration in milliseconds for reading a streamed response body (0 uses the default stream timeout: 60s for generic SSE, 300s when LLM telemetry is active). |
| `params.max_events` | int |  | Maximum number of streamed events/lines to read before closing the stream (0 uses default 10000). |
| `params.max_body_bytes` | int |  | Maximum total bytes read from a streamed response body (0 uses default 16 MiB). |
| `params.stop_on_event` | string |  | Stop reading an SSE stream cleanly when an event with this event type is received. |
| `params.stop_on_data` | string |  | Stop reading an SSE or NDJSON stream cleanly when an event payload matches this exact string (for example [DONE]). |
| `params.require_stop_event` | bool |  | Fail the request with stream_truncated or stream_timeout if the stream ends before receiving stop_on_event or stop_on_data. |
| `params.llm` | bool |  | Enable LLM inference stream and response telemetry (TTFT, TPOT, ITL, token counts, finish_reason, and quality checks) on this HTTP request. |
| `params` | object |  | Protocol-specific request options. |
| `soap` | object |  | SOAP-only: {action, operation, body_mode (raw_xml\|generated)}. |

## Protocol: websocket

### `ws_close`

Closes the WebSocket connection.

Protocols: websocket, http

### `ws_connect`

Opens the WebSocket connection.

Protocols: websocket, http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `target` | string | yes | WebSocket URL (ws:// or wss://); relative paths resolve against config.base_url. In an HTTP script the handshake shares the script's cookie jar and TLS settings, so a socket opened after an HTTP login carries the session cookie. |
| `headers` | object |  | Handshake request headers. |

### `ws_dispatch`

Waits until the next callback interval and dispatches queued messages serially.

Protocols: websocket, http

### `ws_on_message`

Registers serial per-VUser message callbacks for the current connection; reconnect requires registration again.

Protocols: websocket, http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `control` | object | yes | control.steps executes for each queued message; var.ws_message and var.ws_message_type contain the event. |

### `ws_ping`

Sends a ping control frame.

Protocols: websocket, http

### `ws_receive`

Waits for the next inbound message.

Protocols: websocket, http

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `params.timeout_ms` | int |  | Receive timeout in milliseconds; zero through 3600000. |

### `ws_send`

Sends a message over the open connection.

Protocols: websocket, http

Requires one of: `body`, `body_file`

| Field | Kind | Required | Description |
|-------|------|----------|-------------|
| `body` | string |  | Message payload; template variables are expanded. |
| `body_file` | string |  | Local file containing the message payload. Resolved by ParseFile relative to the script directory, confined to that directory, then stored as inline body. Not accepted by API uploads; use body there. |
| `params.type` | enum |  | Message frame type; defaults to text. One of: `text`, `binary`. |

