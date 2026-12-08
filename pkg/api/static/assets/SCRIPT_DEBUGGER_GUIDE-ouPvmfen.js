var e=`# Script Debugger Guide

The Script Editor debugger runs a DSL script through the controller replay engine and exposes a replay session that can be inspected, paused, stepped, stopped, and exported.

## Author and Debug workspace

The left outline is a tree of Init, Actions, and Teardown, one line per step, with transactions as collapsible groups. A sub-transaction around one step folds into that step's row, named for what it measures; one around several steps is a nested group. Start and end markers stay in the script but are not rows: select a folded step to rename or remove its sub-transaction in the context panel, or turn on **Show markers** to see every marker as a row. Salesforce Aura calls read as \`Class.method\` (for example \`DCIController.getBaggingOrderCount\`, the class taken from the request), a step drops the name of the transaction around it, transactions drop the prefix they all share, and a name repeated in a transaction gets a number (\`getActions #2\`). A long name is cut at its end on a word boundary to fit, and the full name shows on hover or focus. **Expand all** and **Collapse all** open or close every transaction; a script with more than 200 steps opens with its transactions collapsed, except the one holding the selection.

The search box matches the names as shown and keeps each match's transaction open; it also opens a sequence or block whose request or step matches. Arrow keys move through the tree (Right opens a group or steps into it, Left closes it or returns to its parent) and Enter selects. Debug's sidebar is this same outline, with a breakpoint dot in the gutter of each step, sub-step and request (click it, double-click the row, or press \`F9\` or \`Cmd/Ctrl\` + \`B\`; an open sequence's **All requests** row sets or clears every request's breakpoint) and each step's pass, fail or running status; every execution, loop passes included, is in **Timeline**. Below the outline, Debug's **Parameters** section (collapsed by default so the step outline keeps vertical space) opens a parameter's uses and its captured values.

An action type without a dedicated editor (live tables, Kafka, Event Hubs, SAP GUI, Java Vuser runs, cookies, error messages and the like) is edited by a form built from the controller's action catalog, under **Settings**: it shows the fields that type (or, for a live table, that operation) takes and lists any it does not recognise with a Remove button; it never shows HTTP request fields. A field the engine resolves templates in (a target, a header value, a catalog field, the request body) has an **Insert reference** button, and typing \`{{\` lists the same references in place: the script's parameters, data columns, what earlier steps save (a value saved inside an \`if\`, a \`switch\` case or a loop is marked as possibly unset; another branch and a sibling parallel lane are left out), environment and run values, secret names, and built-in functions. Pick one and the editor writes the syntax. The same menu turns the field's value, or the selected part of it, into a parameter, reviewing the other places with the same text first. A reference nothing defines is flagged under its field before any replay, with fixes: a similar name, an extractor on the nearest earlier step with a response, or a new parameter. The context panel lists what the selected step produces (extractor names, a table step's results) with **Insert** (into the field you last edited), **Copy** and the steps that read each one.

Shared-data steps are inserted by what they do (**Read the next row**, **Lease a row**, and four linked workflows such as **Lease, process, acknowledge**); see the user guide's data pools section. In the debugger, **Create tables from this script** under Debug options › Isolated live tables adds a sandbox table for each alias the table steps use, and a replayed table step shows its row as a table with its status, record ID, version, revision and count. A failed table step explains what happened beside it; a change whose outcome is unknown is never offered to run again, since it may already have been made. The script's documents are fixed tabs above the editor: **Action editor**, **DSL**, **Runtime settings** (its seven groups, from Target & identity to Errors, logging & diagnostics), **Data and parameters**, and, for imported scripts, **Source Mapping**. Rename the script in place in the top bar. Bulk action operations open from **Overview & bulk** in the **Action editor**.

In **Author**, the **Action editor** follows the selected step (**Request**, **Correlation & checks**, **Timing**, and **Metadata**), while the right context panel shows companion details. HTTP request bodies edit inline under **Request** (pausing line wrapping on large payloads with an inline toggle), keeping selection-based parameterization. For Salesforce \`/aura\` form requests, **Aura envelope** decodes \`message.actions[]\`, \`aura.context\`, and \`aura.token\` into editable action cards, parameter JSON, and the whole \`aura.context\` JSON (including \`loaded\`), alongside the raw URL-encoded body, and Debug's **Resolved Body** (or the request snapshot) offers the same **Aura envelope** and **Raw form body** tabs, read-only, for the body as sent with runtime values resolved. The Script JSON and request body editors indent on Tab; press Esc, then Tab to leave one, or turn on **Tab moves focus** in the editor toolbar. Parameter summaries link to the single **Data and parameters** editing workspace; usage links open the correct location in full-script source.

**Correlation & checks** lists the step's **Saved values** and **Checks**. Add a check by what it tests, worded as a question: for HTTP, **Status is …**, **Response contains …**, **Response does not contain …**, **Header contains …** and **Finishes within … ms** (less common checks under **More checks**); for a browser, **Element is visible**, **Element text is …**, **Page title is …** and **URL contains …**; for a database, **Returns … rows**, **Changes … rows** and **First value equals …**. **Save a value for later steps** adds a saved value, and plain left/right boundaries edit as two fields. Each field is labelled, and an expected value can be a reference (a status too, such as \`{{var.expected_status}}\`). Every row shows its result against the response the step's last replay captured, re-checked as you edit, so a new check or a changed boundary needs no new replay; a check the response cannot answer (an element check, a reference the replay had no value for) says so, and an element check shows the step's own replay outcome until the script changes.

In Debug, select text in an executed step's **Response** to use it: **Check that the response contains this**, **Save this as a value** (boundaries are suggested from the text around it, the shortest that save exactly the selection), or **Use this value in later steps**, which lists every later request that sends the same text (URL, body and header values, including the requests of a later sequence, or the later ones of a step's own sequence when it runs them in order) for review: choose the uses and the name, then **Replace**. **Check that the status is …** adds a status check; on a step that already checks another status it becomes **Change the status check from … to …**, so the step never holds two checks that cannot both pass. A step that checks for an error status (400 or above), as the negative tests of an imported collection do, is not offered a change to the status the target answered: a note says the target did not reproduce the error. Text in a formatted view that is not in the response as sent cannot be used. A response the replay kept only in part, or redacted, cannot show that text is missing, so a check or saved value that finds nothing in it is left to the next run; a value is not saved from a redacted response, nor from the very end of a partial one. These write to the step's Saved values and Checks, so Undo, Redo and the script's JSON work as for any edit. They are offered while the script's steps are where the replay left them; added checks and replaced values do not change that, but a moved, added or renamed step does, and a new replay is then needed; the checks say so, as they do for a step the last replay did not run.

At narrow widths, use **Outline**, **Editor**, and **Context** (in Debug, **Inspector**) to select a pane; Browser Debug offers the same three, with its integrated evidence in **Editor**. Debug action navigation remains available whether the logs/problems dock is expanded or collapsed. In Debug the outline takes the same keys. In either workspace, \`F9\` or \`Cmd/Ctrl\` + \`B\` toggles the breakpoint of the outline row with keyboard focus, which arrow keys move without selecting it.

Debug normally starts from the **Debug** menu at the head of the session bar (the top bar keeps Save; it has no Debug button). Open it and pick how the run goes; arrow keys move between the modes, Enter starts one and Escape closes the menu:

- **Run a single iteration** runs one iteration to the end without pausing at breakpoints.
- **Run N iterations** runs the count in the menu's **Iterations** field (1–100) to the end, also without pausing at breakpoints.
- **Run to breakpoint** runs one iteration and pauses at the first enabled breakpoint; it is unavailable until one is set.
- **Run to selected action** runs prerequisites and pauses at the selected action (or, during a paused run, stops at its next matching execution).
- **Run in step mode** runs one iteration paused before its first action.

None of these depends on the **Step through (start paused)** option in Debug options; **Break on failure** applies to all of them. \`F5\` starts one iteration that honors breakpoints and **Step through (start paused)**, or continues a paused session. While the script has replay blockers, the button reads **Resolve N blockers** and opens them instead. While only the saved copy is blocked and your unsaved changes would clear it, the button reads **Save and debug**: it saves, then starts one iteration as \`F5\` does, honoring breakpoints and **Step through (start paused)**. The **Debug** menu returns once the saved script is ready.

**Debug options** shows the core execution and capture settings upfront, with expandable disclosures for **Session overrides**, **HAR capture** (for HTTP and browser scripts), **Session variables**, **Isolated live tables** (when the script uses live-table steps or has sandbox seeds), and **Run identity & profiles**—each badged with its active state and auto-expanded when overrides or validation errors exist. While debugging, **DSL**, **Data and parameters**, and **Runtime settings** are read-only so a replay never alters your draft unintentionally (**Edit in Author** returns to the same tab in Author); **Runtime settings** opens on **Session overrides & effective** alongside **Script defaults (read-only)**. Under **Session variables**, review or edit key/value overrides in a table (with **Edit as JSON** to edit raw JSON): a variable named \`data.<dataset>.<column>\` overrides \`{{data.<dataset>.<column>}}\` for that session, while script parameters cannot be overridden per session. **After a failure** decides whether the session continues to the next action or stops the iteration; by default it does what a test run of the script would (continue, unless the script stops on error). **Break on failure** pauses at the failed action first. **Run identity** is the value of \`{{run.id}}\` in the session; left blank, each session uses its own \`debug-<session id>\`, so a script that tags requests with its run can be debugged as it runs in a test. Reset restores debugger defaults; these options do not modify saved runtime settings.

With **Follow execution** on, a paused session selects and scrolls to the action about to run and shows its **Next request** with the values the session holds now; a reference with no value yet stays as written, and secrets stay hidden. Select an executed action to see its evidence. **Checks & readiness** sits next to **Debug options** in the session bar and distinguishes static checks from runtime prerequisites and recorded replay evidence.

Debug evidence shows runtime values as the protocol sent and received them (URLs, headers, bodies, typed values and variables), so you can see what each step did while keeping secret-store values out of session output. Values resolved from the project's secret store (\`{{secret.*}}\`) show as \`[REDACTED]\` across session events, variables, logs, the final report, and exports. Credentials written in the script are not secrets and the debugger shows them as the script holds them, whatever \`config.log.redact_run_evidence\` says; that setting governs test-run evidence and the text apexctl prints itself ([apexctl console text](RUNTIME_SETTINGS_PARITY.md#apexctl-console-text-follows-the-run-evidence-setting)), not debug sessions. A session whose script references a project secret keeps no screenshots, which could show the value on the page. The same holds for a credential typed into a debug or run override (a password, token, user name or credential-shaped header or environment value): the controller stores it as a run secret, so a browser session or browser group that uses it keeps no screenshots and records no browser HAR. The step evidence says so ("Screenshots were not kept", "No HAR was recorded"); a credential written in the script keeps both.

Selecting a parameter in Debug keeps its authored definition separate from runtime receipts. **Current paused state** shows whether the engine has prepared or actually resolved the parameter, its update policy, and its last actual-use receipt. Each-occurrence values describe the last resolution; they do not predict the next value or prove request acceptance. A seed or extracted variable with the same unqualified name is not parameter evidence. Historical values require an explicit history selection, and evidence from a different draft is labeled separately.

## Session runtime overrides

**Debug options** includes a **Session overrides** section for temporary runtime settings that apply to the next debug run only: it exposes the base URL, a summary of active overrides with reset and promote actions, and a handoff to the **Runtime settings** tab (**Session overrides & effective**) for the full editor covering HTTP, SOAP, think time, error handling, logging, and default headers to add or replace (a header an action sets itself still wins). Each field shows where its value comes from, and the count on **Debug options** includes them. Overrides never change the script.

- **Precedence.** Debug options win over session runtime overrides, which win over the script's runtime settings, which win over engine defaults. **After a failure** and **Ignore think time** therefore override the session runtime overrides for error handling and think time, and the **Log level** Debug option filters only the debugger log, while **Log level** in session runtime overrides sets the script's VUser logging. Pacing is skipped in single-VUser debug replay.
- **Saved script or editor copy.** When the script is saved, has no unsaved edits and its saved revision is loaded, the run sends no script: the controller applies the overrides to the saved script, so imported credentials and a Java VUser approval stay valid. Otherwise the run sends the editor's copy and the overrides apply on top of it. On an approved Java VUser script, overrides that change the classpath, JDK, VM parameters or actions, or move it into thread mode, are refused; make those changes in the script and re-approve it.
- **Browser replay.** Native browser replay applies the overrides too, over the browser settings the session mirrors from the script.
- **Credentials.** A credential typed into a session override is treated as a secret for that session: it is hidden in session output, and a browser session that uses it keeps no screenshots and records no browser HAR.
- **Promote session overrides to script** writes the values into the script's runtime settings as an unsaved edit and clears the session overrides. Save the script to keep them; the next debug run then sends the editor's copy.

The API takes the same overrides as \`runtime_overrides\` on the replay and debug start routes; the [runtime override rows reference](RUNTIME_SETTINGS_PARITY.md#runtime-override-rows) describes the row.

## Investigating a run

The transport shows Run, Pause or Continue according to the session state. **Follow execution** follows new evidence; selecting an older execution turns following off. **Go to current action** returns to the current execution position. The selected evidence and the execution cursor are labeled separately. After a failure, Continue still follows the script error policy: stop-on-error ends the iteration rather than running subsequent actions.

Clicking the topbar issue badge in Debug opens and focuses **Problems** in the bottom dock, which separates runtime failures from validation/editor issues. Steps whose execution blockers refuse a run lead the list under **Blocking replay (N)**, each with **Select in Author** (opens the step on its repair) and **Delete blocked action** (removes the step from the draft; a step inside a sequence or block goes on its own, and a block it empties goes with it). Select a runtime failure to open that exact action and iteration. **Timeline** groups completed executions and supports action search, failure filtering, duration, and evidence navigation. Session lifecycle messages remain available in a disclosure. **Engine logs** includes a **Raw text** view; filtered-out logs are distinguished from uncaptured logs.

**Variables** includes two subtabs: **Current values** (showing variables and parameters in the watch table) and **Parameter sources & refresh cadence** (a sortable, filterable table of parameter definitions, value sources, refresh cadence, and row allocation). **Current values** defaults to **Current paused state**. It displays actual VUser bindings, parameter runtime receipts, original source-row numbers, and active execution frames only while the engine holds the reported boundary. Repeated inspection does not consume a parameter reference, allocate a row, advance random selection, or evaluate a template. Empty arrays clear previous bindings; empty values, redacted values, omitted values, and bounded detail are distinguished.

A pause request while an action is executing remains unavailable until the engine reaches a held boundary. Continue, Step, Stop, terminal completion, lost session ownership, and cancellation revoke current values. Completed-run values remain historical. Choose **Retained history** or **Selected execution (after)** explicitly to use searchable, pinned watches and the existing variable timeline; reconstructed seed/extraction history cannot fill missing current values.

**Active runtime frames** links to the exact unchanged authored source when it can be resolved. Original row numbers are 1-based, exclude the header, and retain shard/allocation offsets. Frames identify the current phase, nested control flow, loop iteration and isolated parallel branch; they do not expose private per-frame storage. Concurrent HTTP groups capture only the parent before preparation/dispatch and after all children join. Current values are available only while that hook actually holds a pause; an after-action hold is failure-only.

## Capture and run profiles

**Evidence capture** is separate from log verbosity. Diagnostic capture requests successful HTTP/SOAP/Java HTTP message detail, bounded to 100 messages, 64 KiB per message and 4 MiB total; backend redaction and retention limits still apply. Browser diagnostic capture uses per-action screenshots. Other protocols use their native evidence support. **Failures only** reduces capture; **Use saved runtime settings (custom)** leaves the script's capture settings intact. These capture choices do not change the saved script.

The **Run configuration** tab in the right rail presents **Effective run configuration** in a table identifying the target, draft/saved status, capture, network trace, iteration count and failure policy, plus parameter selection controls. Named run profiles store only execution controls in the browser: they exclude seed-variable values, credentials, target URLs, and captured evidence.

**Recent runs** retains up to five completed runs in the current editor session, with protocol-appropriate evidence. Pin a comparison baseline to inspect differences in outcomes, assertions, resolved requests, responses, variables and configuration. This is temporary editor history; use **Export session** before closing. The export includes the captured run controls (the requested iteration count and network trace among them) and retained evidence; seed-variable names are exported without their original input values.

## Completion summary

When a debug run completes, fails, or stops, **Summary** opens in the main debug
workspace. It shows the run outcome, source revision, elapsed time, and retained action
counts, with **Export session** and (when retained traffic is available) **Download HAR**
at the top of the summary and two tabs below: **Transactions** and a sortable, filterable **Errors and warnings** table. For a saved script, **Save run** sits beside **Export session** and **Download HAR**.

**Inspect** opens an action's evidence, and the debugger's tabs return to the evidence
views. To check the current draft, start a new run from the **Debug** menu.
Editing the script leaves the completed snapshot intact and marks it as results
from an earlier draft. Dropped or truncated evidence is identified.

The **Transactions** tab includes the **Transactions** table and the **Execution waterfall**.
The **Transactions** table lists the transactions defined in the run's script,
with pass/fail status, phase, start time, end time, elapsed time, and a horizontal phase
**Waterfall** bar. Expand a parent
to inspect subtransactions, page requests, and repeated executions; **Inspect**
opens the corresponding debugger evidence. The elapsed-time column consistently
uses retained start/end timestamps, preserving sub-millisecond precision during
calculation. Steps also show their recorded action time separately.
Elapsed time includes debugger pauses, think time, and work between children;
it is not the engine's transaction response-time metric. Below the table, **Execution waterfall**
renders the full Chrome DevTools-style horizontal phase waterfall (**Waterfall** and **Duration**
scales, phase legend, redirect hops, and **Timing breakdown** inspector) across all retained
events in the run.

A parent's elapsed time need not equal the sum of its children: gaps contribute
time outside children, while concurrent/overlapping child spans must be counted
once. Expanding a parent shows the reconciliation: child elapsed spans minus
duplicate time from overlapping children plus time outside child spans equals
parent elapsed time.
Only immediate children are counted, avoiding nested double counting. Subtransactions
use their declared parent, including overlapping siblings. Repeated
executions include the elapsed gaps between executions. Displayed values are
rounded, so small rounding differences can remain. The breakdown is withheld
when retained timing is incomplete.

An unfinished transaction has no end time or duration. Manually reported
transactions without captured boundaries leave their timing blank. Transactions with no
execution evidence are marked **Not run**, or **Not observed** when evidence was
dropped. The table retains the original transaction structure after draft edits.

HTTP and browser scripts offer **Download HAR** beside **Export session** in the summary
header when the session retains network
requests. This is a redacted HAR 1.2 derived from observed traffic; its detail follows
the capture options selected before the run. Refused actions
and cache hits do not become dispatched requests. Failed and stopped runs can
still export retained traffic. Summary downloads follow existing debug-session
retention and project access; download evidence before the session expires.

### HAR capture options

In **Debug options → HAR capture**, choose **Retain bodies**: None (the default),
Request only, Response only, or Request and response. Bodies are complete UTF-8
text only and use the existing credential, runtime-secret, and custom redaction
rules. Binary, incomplete, oversized, or budget-exhausted bodies are omitted
whole, with the reason recorded in each HAR entry. An empty retained body is
preserved as empty content.

**Per-body limit** offers 16, 64, 256, or 1,024 KiB; **Total body limit per run**
offers 1, 4, or 16 MiB. Defaults are 64 KiB and 4 MiB. Existing event, snapshot,
and session limits can further reduce retained evidence. HTTP execution reuses
its bounded decoded final response; encoded intermediate response bodies may be
unavailable. Browser content requires a known size and unencoded text; encoded or unmeasured
browser bodies are omitted to keep body reads bounded.

**Retain intermediate redirects** and **Retain detailed timings** are on by
default in the dashboard. Redirect capture observes actual followed requests and
never changes the script's redirect policy. Final, unfollowed redirect responses
remain visible when intermediate hops are off. Timings include measured DNS,
connection, TLS, wait, and receive phases; HTTP can also measure sending. Missing
phases are marked unavailable, and browser wait includes send where the browser
cannot separate them.

Options apply to a new run, can be saved in a run profile, and appear in the
completed summary and HAR metadata. Changing them does not enrich an earlier
run. Native HAR file disposal and session access/expiry rules remain unchanged.

## Saved debug runs

Interactive debug sessions (both single-user and multi-VUser) live in controller memory only for the session retention window (2 hours by default). Use **Save run** from the completion summary of a completed, failed, or stopped run of a stored script to persist a named snapshot in \`script_debug_runs\` for up to 90 days (up to 20 saved runs per script across both modes, pruned automatically by the leader controller when expired). Saving the same session twice returns the existing saved run. Draft runs and native \`replay\` canary sessions cannot be saved (\`409\`); use **Export session** instead. Once the live session expires from server memory (\`404\`), Save is unavailable while exports stay available as long as the browser tab stays open.

- **Single-user disclosure and secret masking:** Saving a single-user run stores what the debugger showed, including runtime variable values and unredacted request/response content. Values resolved through \`{{secret.NAME}}\` stay masked (\`maskDebugSecrets\`); there is no claim of general PII or credential redaction beyond secret-store masking. Client context sent with a save keeps transaction definitions, target, failure policy, iteration/data-source counts, think-time/capture flags, seed variable **names** only, and runtime override **paths** only — never variable values, override values, breakpoints, or script bodies.
- **Multi-VUser disclosure and re-scrubbing:** Saving a multi-VUser (\`concurrency\`) run persists the saved run header, the aggregate summary (bounded to 1 MiB), retained sampled-VUser events, failure records (prioritizing up to 32 failures), and engine logs. Before persisting, saved multi-VUser payloads and summary error messages are re-scrubbed with the session's redaction configuration (\`ScrubReplayActionEvent\` / \`ScrubSensitiveTextWithConfig\`). Raw HAR archives and full unsampled logs remain on live session export only.
- **Size ceiling and trim order:** Evidence payloads default to a 4 MiB ceiling (\`APEXLOAD_DEBUG_SAVED_RUN_MAX_BYTES\`, hard cap 16 MiB). When a single-user snapshot exceeds that limit, the server trims and records counts in this order: browser screenshots, HTML snapshots, network entry bodies, raw output lines, debug/trace logs, compacting oldest passing events, then dropping oldest passing events; non-debug logs and failed events trim last. When a multi-VUser snapshot exceeds the cap, the server trims in this order: sampled passing events (oldest first), info/debug logs, non-sample failure events, error/warn logs, and finally sample failure events referenced by error groups. Reopening a trimmed run shows **"Some evidence was trimmed when this run was saved"** with the trimmed counts.
- **Reopening, exporting, and comparing:** **Saved runs** is a dedicated tab in the debugger center panel (\`?workspace=debug&tab=saved-runs\`) where you can search, filter by outcome, mode, or script revision, sort columns, and inspect a run's full note, revision alignment, trimmed-evidence details, and expiry without replacing your current session. Project editors can open saved single-user and multi-VUser runs in read-only **Saved run** mode on **Summary** (showing tabs, error/event drill-down, **Execution waterfall**, **Debug vs load**, **Export session** for single-user JSON, and **Export JSON** / **Export CSV** for multi-VUser runs; **Recording diff** appears for single-user runs when the script still has a recording), export JSON or multi-VUser CSV directly from **Saved runs**, pick saved single-user runs in **Compare timing between runs** under **Recent runs**, or delete any saved run.
- **Access and audit:** Project viewers see the saved run list and viewer-safe header/summary facts (\`outcome\`, \`protocol\`, \`vusers\`, \`stop_mode\`, \`iterations\`, counts or error rate, elapsed time, trimmed flag, timestamps, creator) and never receive saved evidence payloads, client context, single-user error messages, or targets. Saving (\`script_debug.run.save\`), reading or exporting saved runs (\`script_debug.run.evidence_read\` for single-user reads and all saved-run exports), and deleting (\`script_debug.run.delete\`) emit audit events.

## Routes

Use \`/api/v1/replay/sessions/{session_id}\` for session reads and transport controls; it is the canonical route family. The older \`/api/v1/script-debug/sessions/{session_id}\` routes are still registered but marked deprecated in \`swagger.yaml\`. Browser replay canary sessions still use \`/api/v1/browser-replay/sessions/{session_id}\`.

Start routes (all registered; the \`replay/sessions\` routes are preferred, and the \`debug/sessions\` routes are compatibility wrappers over the same session engine):

- Saved script: \`POST /api/v1/scripts/{script_id}/replay/sessions\` (compat: \`POST /api/v1/scripts/{script_id}/debug/sessions\`)
- Draft script: \`POST /api/v1/scripts/replay/sessions\` (compat: \`POST /api/v1/scripts/debug/sessions\`)

Session controls:

- \`GET /api/v1/replay/sessions/{session_id}\`
- \`POST /api/v1/replay/sessions/{session_id}/pause\`
- \`POST /api/v1/replay/sessions/{session_id}/resume\`
- \`POST /api/v1/replay/sessions/{session_id}/step\` with optional \`{"mode":"into"|"over"|"loop_end"}\`
- \`POST /api/v1/replay/sessions/{session_id}/stop\`
- \`PATCH /api/v1/replay/sessions/{session_id}/breakpoints\`
- \`PATCH /api/v1/replay/sessions/{session_id}/options\`
- \`GET /api/v1/replay/sessions/{session_id}/export\`

## Breakpoints And Stepping

Breakpoints target a phase and action index. Optional \`request_index\` targets an \`http_sequence\` child, and optional \`step_path\` targets structured control-flow leaves such as \`loop[0]\`, \`then[0]\`, or \`requests[1]\`.

**Breakpoint controls** can disable all breakpoints without deleting them. A hit count pauses on exactly that eligible visit (1-based); leaving it empty pauses on every eligible visit. An iteration condition on a nested action targets the innermost loop, zero-based. Editing the breakpoint set resets its hit counters.

**Run to selected action** executes prerequisites from the beginning when no session is active. During a paused session it runs forward to the next matching execution. It adds a one-shot breakpoint, which is consumed when reached, while preserving ordinary breakpoints. Earlier breakpoints, failures, and the script's failure policy can stop execution before the target. It does not replay a request in isolation or reverse execution.

Step modes:

- \`into\`: run one leaf action, then pause.
- \`over\`: run through the current container or sub-request scope, then pause before the next action outside it.
- \`loop_end\`: run to the end of the nearest enclosing control loop, then pause before the next action outside it.

### Editor keys

These keys work while the script editor is open, and \`?\` lists them with the rest:

| Keys | Action |
| --- | --- |
| \`Cmd/Ctrl\` + \`S\` | Save script |
| \`F5\` | Run one iteration that honors breakpoints and **Step through (start paused)**, or continue a paused session |
| \`Shift\` + \`F5\` | Stop the debugger |
| \`F10\` | Step (\`into\`) |
| \`F11\` | Step over the current block (\`over\`) |
| \`Shift\` + \`F11\` | Finish the current loop (\`loop_end\`) |
| \`F9\` or \`Cmd/Ctrl\` + \`B\` | Toggle a breakpoint on the focused outline row; otherwise on the open replay event's step (none while that event is from a replay of an older draft, whose step numbers may now name other steps), or the selected step (any phase, or a request or step inside a block; a nested block itself takes none, since replay pauses only on the steps it runs) |

## Break On Failure

\`break_on_failure\` pauses immediately after a failed action, before the replay engine applies the script failure policy. This lets an operator inspect request, response, variables, condition evidence, and logs before choosing resume, step, or stop.

## Multi-VUser Debug Runs

From the Debug toolbar run menu, choose **Run with multiple VUsers…** to run supported protocol scripts (\`http\`, \`soap\`, \`websocket\`, and \`grpc\`) with multiple concurrent virtual users directly on the controller for shakeout and race-condition diagnosis before launching a full load test.

### What It Checks And Safety Limits

Before launching, the dialog runs server preflight (\`POST /api/v1/scripts/{script_id}/debug/concurrency/preflight\` or the draft equivalent) and enforces controller safety ceilings:

- Protocols: \`http\`, \`soap\`, \`websocket\`, and \`grpc\` only; open-model (\`workload_model: "open"\`) scripts and shared live tables require a managed load test.
- Bounds: up to 50 VUsers, 10 minutes (\`600\` seconds) duration, or 100 iterations per VUser by default, ramp-up strictly shorter than duration, and 1 active multi-VUser debug run per project (unless raised by environment configuration under [Session Retention](#session-retention)).
- Unique data check: preflight warns or blocks when unique parameter pools lack enough rows for the configured VUser count and iterations.

### Live Execution And What Is Unavailable

While a multi-VUser debug run is active, the status strip reports phase, active VUsers, completed iterations, failure counts, request throughput, and elapsed time, with **Stop** (and **Stop immediately** while draining).

Because multiple goroutines execute concurrently:

- Single-VUser stepping (**Pause**, **Step**, **Run to selected action**), breakpoints (**Toggle breakpoint** / \`F9\` / \`Cmd/Ctrl\` + \`B\`), **Break on failure**, single-VUser seed variables, live variable watches during execution, and browser script debugging are unavailable.
- Session pacing overrides apply only during multi-VUser runs (\`Skipped in single-VUser debug replay\` otherwise), unless opted into explicitly for multi-VUser trial runs on supported protocols.
- Full request/response events and engine logs are captured from the configured **Sampled VUsers** subset (up to 10 VUsers) plus captured failure samples, while counts, rates, error groups, and duration percentiles aggregate across all VUsers.

### Reading The Multi-VUser Summary

Once a multi-VUser run finishes or stops, the **Debug summary** opens automatically with headline outcome reasons, VUser lifecycle stats, reconciliation and evidence retention notices, a **How to read this** disclosure, and seven tabs:

- **Overview**: volume totals, VUser and iteration counts, ramp-up vs steady-state timing, and a **Fails only under concurrency** callout when an action failed here after passing in the latest single-VUser run of the same script content under **Recent runs**.
- **Transactions** and **Requests**: sortable tables showing count, failures, interrupted count, error rate, min/avg/P50/P90/P95/P99/max latency, and request bytes. Values prefixed with \`≈\` come from merged duration sketches accurate within 0.5% of rank.
- **VUsers**: per-VUser capture mode (\`Sampled\` or metrics only), status, iterations, requests, failures, average iteration duration, and first/init errors, with **View in timeline** and **Filter logs** actions for sampled VUsers.
- **Errors**: grouped failures by class, phase, action, HTTP status, message, and affected VUsers, with **Inspect sample** to open retained request/response evidence and **Filter logs** to narrow **Engine logs** to affected VUsers.
- **Timeline**: active VUsers, requests/s, failures/s, and P95 latency over time with CSV/SVG chart exports and a shortcut to the per-VUser waterfall.
- **Debug vs load**: compares sampled traces against archived load runs alongside the caveat that controller-to-target network topology differs from generator runs.

Export buttons support **Export JSON**, **Export CSV** (multi-VUser sections for Overview, Transactions, Requests, VUsers, Error Groups, and Timeline), **Save run** (for finished runs of stored scripts), **Download HAR** when retained HTTP evidence is eligible, and **Download log**, plus **Re-run** and **Edit & run** actions. Comparing two multi-VUser runs inside **Recent runs** shows per-row count, failure, and P95 latency deltas.

## Session Retention

Debug/replay session managers keep sessions in memory and prune them with safe defaults:

- Terminal session TTL: 2 hours
- Running idle cancel: 30 minutes
- Maximum retained sessions per manager: 250

Environment overrides:

- \`APEXLOAD_REPLAY_SESSION_TERMINAL_TTL\` or \`APEXLOAD_REPLAY_SESSION_TERMINAL_TTL_SECONDS\`
- \`APEXLOAD_REPLAY_SESSION_IDLE_CANCEL\` or \`APEXLOAD_REPLAY_SESSION_IDLE_CANCEL_SECONDS\`
- \`APEXLOAD_REPLAY_SESSION_MAX\` or \`APEXLOAD_REPLAY_SESSION_MAX_SESSIONS\`

Multi-VUser debug sessions use additional server-side capacity and safety ceilings:

- \`APEXLOAD_DEBUG_CONCURRENCY_MAX_VUSERS\` (default \`50\`, hard ceiling \`500\`)
- \`APEXLOAD_DEBUG_CONCURRENCY_MAX_DURATION\` or \`APEXLOAD_DEBUG_CONCURRENCY_MAX_DURATION_SECONDS\` (default \`10m\`, hard ceiling \`60m\`)
- \`APEXLOAD_DEBUG_CONCURRENCY_MAX_ITERATIONS\` (default \`100\`, hard ceiling \`1000\`)
- \`APEXLOAD_DEBUG_CONCURRENCY_MAX_PER_PROJECT\` (default \`1\` concurrent run per project)
- \`APEXLOAD_DEBUG_CONCURRENCY_MAX_ACTIVE\` (default \`2\` concurrent runs controller-wide)

Persisted snapshots saved via **Save run** (\`script_debug_runs\`) are retained separately:

- Retention TTL: 90 days (pruned automatically by the leader controller)
- Maximum saved runs per script: 20 across both modes
- \`APEXLOAD_DEBUG_SAVED_RUN_MAX_BYTES\`: maximum saved evidence JSON size per run (default 4 MiB / \`4194304\` bytes, ceiling 16 MiB / \`16777216\` bytes)

Setting very high values effectively disables pruning for local diagnostics, but production deployments should keep bounded retention.

## Logs And Exports

\`log_level\` accepts \`trace\`, \`debug\`, \`info\`, \`warn\`, or \`error\`. Lower-severity messages are filtered before they enter the session logs and raw output.

Exports default to JSON and include the current session state. \`?format=log\`, \`?format=txt\`, or \`?format=text\` returns raw debugger output as text, and \`?format=csv\` returns a structured multi-section CSV summary for multi-VUser debug sessions.

## Operating Notes

Pause and break-on-failure waits are signal-driven: replay goroutines block until resume, step, stop, or terminal cancellation wakes them. Stop is idempotent for existing sessions, so clients can retry a stop request safely.

Full debugger responses include a session incarnation, a decimal-string state revision, and a versioned full runtime-state replacement. Unavailable state has an explicit null snapshot. The client rejects foreign, stale, malformed and conflicting updates and resynchronizes through a trusted session read. Leaf WebSocket updates carry identity, revision and status without repeating binding maps. Revision exhaustion permanently disables current-state evidence for that session.

Runtime projection applies strict redaction before display limits and omits whole values that cannot be safely inspected. It bounds the combined receipt count to 256, frames and rows to 64 each, authored text to 4 KiB per field, and the snapshot to 64 KiB, with separate private inspection/work limits. A classification failure removes all runtime detail for the run, including older retained evidence and exports. These debugger receipts establish local replay behavior; they do not qualify a physical browser or prove Salesforce session fidelity.

### Source Mapping review

The source and destination comparison stays at an equal 50/50 split. **Focus source**
or **Focus destination** temporarily expands one pane; **Return to comparison**
restores both. **Expand workspace** hides the surrounding sidebars.

Start with **Mapped context** to inspect the selected source span and its destination
with nearby lines. Original document line numbers remain visible. **Full document**
shows the complete captured file and destination document. Selecting a mapping again
recenters the code inside its panes. **Show mappings** opens the searchable, sortable
mapping list; arrow keys and Home/End select rows. Bracket keys move between
unacknowledged review or unsupported items when focus is in Source Mapping.

Conversion status, runtime support, and review annotations are separate. Record an
**Acknowledged** or **Needs changes** decision with a note, then save the script.
The annotation retains the current reviewer identity, time, import revision, and
destination content identity. It does not grant execution approval.

Saved mappings follow uniquely matching content through reordering. Edited, missing,
or duplicate targets are explicitly unresolved; inspect the current draft and use
**Re-link to this destination** to establish a new connection. Re-linking clears the
previous decision. Review decisions become stale when their import or destination
revision changes.

**Review baseline** is the saved reference captured when review bindings were first
established. For an older script, it is not proof of the original generated import.
**Current draft** includes current edits. The source file picker includes every
captured file, including files without mappings; omitted and truncated files are
listed separately. **DSL without source origin** opens the affected destination
items for inspection.

Copy controls distinguish mapped excerpts from whole documents. **Export filtered
mappings** exports the current result set, conversion/runtime status, current target
identity, and review annotations, including stale decisions.

## Imported runtime settings and HTTP capture

A saved source value can be dormant: the selected think-time/pacing mode, an
explicitly disabled parent, a different active profile, or the absence of a
source operation can make it unused. Every selected runtime row retains its
value and mapping explanation. Optional \`reason\` metadata distinguishes
\`disabled_feature\`, \`unused_mode_value\`, \`superseded_setting\`,
\`protocol_mismatch\`, \`operation_absent\`, \`source_tool_metadata\`,
\`apex_managed_behavior\`, and \`unverified_semantics\`. Zero alone is not evidence
of inactivity. Unverified \`DisableAED\` and \`AedUtf8Values\` remain review-required.

For native HTTP-family scripts, \`EnableSnapshotsInReplay=1\` imports as
\`config.results.message_detail\` with \`mode: errors\`, \`max_items: 128\`,
\`max_item_bytes: 1048576\`, and \`max_total_bytes: 16777216\` (not \`sampled\`, so
imported scripts can be saved into scenarios and launched without enabling the
project \`successful_message_detail\` feature flag). Explicit zero selects \`off\`
and does not change the independent \`config.error_handling.snapshot_on_error\`
policy. \`SaveSnapshotResources\` imports as optional \`include_resources\`;
explicit false is preserved. Missing or conflicting capture selectors do not
enable capture.

This policy applies to debugger replay and load-test archives. Debugger reports
enforce the configured snapshot item and byte limits; exhausted capture budgets
omit snapshots with \`not_retained\` evidence state while execution continues.
Interactive Script Debugger runs use Diagnostic capture by default (enabling
full exchange capture for the debug session while preserving
\`include_resources\`), while opting into \`sampled\` or \`adaptive\` mode in Runtime
Settings for load-test launches still requires the existing project
\`successful_message_detail\` feature flag. Capture records only resources the
replay already fetches, including cached and failed exchanges. It does not turn
on resource discovery, fetch additional URLs, or affect outcome policies.
Captured resources appear beneath the parent action snapshot.

Resources share the parent evidence envelope and operator-owned limits. Resource
capture additionally caps a parent at 80 entries and the smaller of one quarter
of its byte envelope or 256 KiB. Text bodies exceeding 32 KiB and opaque binary
bodies are omitted, rather than retaining unredacted prefixes. Headers are
bounded and credentials are redacted; runtime secret redaction also applies.
\`response_body_state\`, \`truncated\`, and \`omitted_resources\` distinguish missing
or limited evidence from empty responses. Debugger and distributed transport
limits can further reduce retained evidence. An additional 16 MiB process-wide
in-flight resource-evidence ceiling omits optional evidence on exhaustion; it
does not compete with the response-reader budget required for executing requests.

The import is partial parity: these are bounded APEX exchange diagnostics, not
LoadRunner snapshot files, browser screenshots, or complete local resource
mirrors. Existing scripts are unchanged; re-import to a new draft to obtain new
mappings. Diagnostic policies can be edited in the script's Runtime settings ›
Errors, logging & diagnostics, in the import review, or in a scenario's or
group's Runtime settings › Errors, logging & diagnostics. A scenario \`results\`
override without \`override_fields\` replaces the whole section; one with
\`override_fields\` (what the dashboard editors save) changes only the listed fields,
and the rest inherit. Omission inherits the existing policy. See the
[runtime override rows reference](RUNTIME_SETTINGS_PARITY.md#runtime-override-rows).
`;export{e as default};