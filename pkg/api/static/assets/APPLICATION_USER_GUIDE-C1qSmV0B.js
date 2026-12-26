var e=`# APEX Load User Guide

APEX Load is a Kubernetes-native performance and load testing platform. This guide
walks you through the application end to end — from signing in and finding your way
around, to authoring a test script, assembling a scenario, launching a run, watching
it live, and reading the results.

It is written for the people who run performance tests: engineers, SDETs, and
performance analysts working in the dashboard. For administrative tasks (managing
users, roles, the generator fleet, and system settings) see the [Administration](ADMIN_USER_GUIDE.md).
For automating APEX Load from CI/CD or scripts, see the [API & Automation](API_USER_GUIDE.md) and the [API Reference](#/swagger).

If you have never used APEX Load before, open [Your first test](HELP_CENTER.md#build-and-run-your-first-test) and
come back to the reference sections afterwards.

## What APEX Load Does

APEX Load drives realistic load against your applications and reports how they behave
under it. A few concepts recur throughout the product:

| Concept | What it is |
| --- | --- |
| **Virtual user (VUser)** | One simulated client. During a run it executes your script's actions repeatedly against the target system. |
| **Script** | What a single virtual user does, expressed in a JSON-based DSL with \`config\`, \`data_sources\`, \`parameters\`, \`init\`, \`actions\`, and \`teardown\` sections. There is no proprietary scripting language to learn. |
| **Scenario** | The runnable load model: which scripts run, how many VUsers per group, how fast they ramp, how long they run, and which runtime settings apply. |
| **Run (test)** | One execution of a scenario against a chosen application and release. A run produces live metrics and an archived report. |
| **Generator** | A worker that actually drives the VUsers. A run is distributed across the generator fleet. |
| **Transaction** | A named, timed unit of work inside a script. Response-time percentiles and SLA verdicts are reported per transaction. |

APEX Load can drive HTTP/1.1, HTTP/2, and HTTP/3 (QUIC), SOAP/WSDL, Java-over-HTTP
(\`java_http\`), governed Java Vuser (\`java_vuser\`), WebSocket, gRPC, messaging (JMS,
Kafka, Azure Event Hubs), databases, network protocols, and browser replay — so one
platform covers API, integration, and end-to-end load. A device observer measures one
real phone or tablet, through Appium, while that load runs.

Work is organized as a hierarchy: **Domain → Application Repository → Category →
Project → Release**. The **Project** is the boundary for access control, scripts,
scenarios, and results; the **Release** gives you release-over-release trend
comparisons.

## Ways To Use APEX Load

APEX Load meets you where you work through three surfaces:

| Surface | Use it when |
| --- | --- |
| **Hosted browser dashboard** | The primary, zero-install experience, served by the controller. Everything in this guide refers to it unless noted otherwise. |
| **Desktop workspace** | You want a local controller with local storage that can sync with a remote workspace — offline authoring, or a workstation that cannot reach the shared controller. The dashboard inside it behaves the same. |
| **\`apexctl\` command line** | Headless runs from a terminal or a CI/CD pipeline, and local script validation before you ever open the dashboard. |

## Quick Start: Your First Test

The shortest path from an empty workspace to a report is a step-by-step walkthrough in
[Your first test](HELP_CENTER.md#build-and-run-your-first-test), which includes a local sample target and a
ready-to-load script. In outline:

1. Set your **Domain**, **Project**, and **Application/Release** in the left sidebar;
   scripts, scenarios, and results are all filtered by it.
2. Create or import a script, add at least one assertion, then **Validate**
   and choose **Debug > Run a single iteration** (see [Validating And Replaying](#validating-and-replaying)).
3. Build a one-group scenario, launch it from **New run**, and watch it in
   **Command Center**.
4. When the run reaches \`COMPLETE\`, read the report from **Results** and pin it as the
   release baseline.

The sections that follow explain each step in depth.

---

## Signing In And Getting Oriented

How you sign in depends on how your deployment is configured — typically single
sign-on (OIDC) or an authentication gateway. Once you are in, the **left sidebar** is
your main map:

| Sidebar item | What it is for |
| --- | --- |
| **Dashboard** | Live overview of tests and recent activity. |
| **New run** | Launch a run from a scenario, and manage run schedules. |
| **Command Center** | Active-run overview and live run controls. |
| **Results** | Browse completed runs and their reports. |
| **Scripts** | Author, import, and manage test scripts. |
| **Scenarios** | Assemble scripts into runnable load models, and manage execution plans. |
| **Repository** | Manage applications, releases, projects, and shared assets. |
| **Monitoring** | System health, telemetry, the generator fleet, and the run calendar. |
| **Help & documentation** | The page you are reading, plus API & Automation and the generated API Reference. |
| **Access** | User bindings, service accounts, and activity. Only appears if you hold one of the access-management capabilities. |
| **Settings** | Your and (for administrators) system-wide configuration. |

At the top of the sidebar is the **scope selector**: choose a **Domain**, then a
**Project**, then an **Application/Release**. This scope filters what you see across
the whole app — scripts, scenarios, and results all follow the selected project. Set
your scope first; most "I can't find my script/run" confusion is a scope mismatch.

### Getting Around By Keyboard

Navigation shortcuts are two-key sequences: press \`g\`, release, then the second key.

| Keys | Goes to |
| --- | --- |
| \`g\` \`d\` | Dashboard |
| \`g\` \`c\` | Command Center |
| \`g\` \`n\` | New run |
| \`g\` \`t\` | Scenarios |
| \`g\` \`s\` | Scripts |
| \`g\` \`e\` | Shared assets |
| \`g\` \`p\` | Repository |
| \`g\` \`r\` | Results |
| \`g\` \`v\` | Activity |
| \`g\` \`m\` | Monitoring |
| \`g\` \`f\` | Fleet |
| \`g\` \`l\` | Schedules |
| \`g\` \`h\` | Help & documentation |
| \`g\` \`,\` | Settings |
| \`g\` \`a\` | Access (when you have access to it) |

Global keys:

- \`Cmd/Ctrl\` + \`K\` (or \`Ctrl\` + \`Shift\` + \`P\`) opens the **command palette**, which
  searches pages and actions. It works even while you are typing in a field.
- \`?\` opens the shortcut help panel, which also lists the shortcuts that only apply to
  the page you are on.
- \`Cmd\` + \`[\` or \`Cmd\` + \`←\` (macOS), or \`Alt\` + \`←\`, goes back (\`Backspace\` no longer does, so a stray press
  outside a field keeps your place); \`/\` focuses the current page's search or filter box.
- \`Cmd/Ctrl\` + \`=\` / \`-\` / \`0\` zoom the interface in, out, and back to normal. The
  command palette offers the same three zoom commands.

The script editor adds its own keys while it is open; see **Editor keys** in the
Script Debugger guide.

## The Dashboard

The **Dashboard** is your landing page and live overview. Use it to:

- Review acceptance outcomes and archive coverage for the selected release.
  **COMPLETE** describes execution; it does not establish performance acceptance.
- See active and queued tests, inspect wait reasons, and open the selected queued
  run in **Command Center**.
- Watch real-time metric history — throughput, response time, and error rate — for
  active runs.
- Find completed runs by name or reference and filter by period, execution,
  evidence availability, or acceptance. At narrow widths, expand **Run details**
  for configured load, duration, and archive record counts.
- Use **Load comparison** for selected series at matching load levels and
  **Release trend analysis** for named transaction attempts. The page explains
  missing samples and baseline requirements; one run cannot establish a trend.
- Jump straight into a run's **Command Center** or open a finished run's report.

**Needs attention** puts current issues and queued work ahead of grouped historical
archive gaps. Missing archives have unknown publication progress unless recorded
evidence says otherwise. Run-data freshness, live-stream connectivity, and
system-wide health are shown separately; stale or missing data is not proof of
a healthy workload.

## Authoring A Script

Scripts live under the **Scripts** page. From there you can create a new script,
open an existing one in the **Script Editor**, clone one, or import from an external
format.

In **Author**, select a step in the outline to edit its properties in the main
**Action editor**. Selecting a step keeps whichever tab is open, so **DSL** and
**Source Mapping** follow the selection. The outline is a tree of transactions and steps: a
sub-transaction around one request folds into that request's row, under the name
of what it measures (Salesforce Aura calls read as \`Class.method\`), and a script
with more than 200 steps opens with its transactions collapsed. The editor opens on the first problem, or on the first action when
there is none. Rename the script in place in the top bar. **DSL**, **Runtime settings**, **Data and parameters** (which holds the script's parameters, datasets, and **Data a scenario supplies** alongside the right-rail **Parameters**, **Help**, and **Agent** tabs), and, for imports, **Source Mapping** are always available
as tabs above the editor. **Overview & bulk** exposes multi-step selection and reusable
block tools. **Add Action** stages a new action or block: choose its phase and
place it before, after, inside a supported block, or at the end of the phase.
Canceling insertion leaves the script unchanged.

To time several steps as one transaction, select them in the outline and right-click
(or press Shift+F10) to open the row menu, then choose **Wrap in transaction…**.
Cmd-click (Ctrl-click on Windows and Linux) adds or removes a row, Shift-click or
Shift+arrow keys select a range, and Escape clears the selection; with two or more rows
selected, a bar above the outline also offers **Wrap in transaction…**. The transaction name
defaults to the selected action's name (or the first action's name when multiple rows
or a group are selected) and can be edited before confirming. Choose how it is timed:
**Timed span** brackets the rows with a start
and end marker and times everything between them, think time included; **Grouped**
(top-level steps only) measures each selected step under the name. A span can wrap
transactions inside a new one, and steps inside an if, loop, switch or parallel block,
as long as all the rows sit in the same list and the span holds both ends of every
transaction it touches; a sequence's requests are timed by the sequence. A long
script opens with its transactions collapsed; a transaction you wrap opens to show what
it contains. The same menu renames a transaction (its sub-transactions and tagged
steps follow), inserts a step before or after the row, duplicates a step, saves the
rows as a block, and deletes them. **Remove transaction** always keeps the actions
inside: its start and end markers go and its steps stay. When the transaction contains
sub-transactions or nested transactions, you can choose to remove only the transaction
(keeping its sub-transactions, promoted to transactions of their own or moved up under
its parent) or remove the transaction and its sub-transactions together while keeping
every action inside as a plain step.
Undo reverses each of these.

Use **Undo** and **Redo** for document changes, including action properties,
runtime settings, and insertions. The keyboard shortcuts are Cmd/Ctrl+Z and
Cmd/Ctrl+Shift+Z; code editors retain their own text history. **Review changes**
compares the current script with its last saved version. Saving retains the
selected action.

**Author Problems** collects current draft issues, including what blocks or weakens
replay (review gates, missing values, project secrets), lists blockers first, and links
each one to the action or field it concerns, including nested steps. Validation and debug evidence are tracked
separately from saved state; an earlier debug result does not validate later edits.

The request body editor supports JSON, XML, and plain text, with syntax checks,
find, explicit formatting, template completion, and selection parameterization.
Its masked template preview does not execute requests or resolve runtime values.
In **DSL**, use **Edit in Full Script JSON** for whole-document editing, then
**Apply changes** or **Discard JSON edits**. Invalid JSON keeps recovery controls
available and cannot be applied.

### Script Anatomy

Coming from LoadRunner or JMeter? Start with [DSL scripting for LoadRunner & JMeter operators](HELP_DSL_OPERATOR_GUIDE.md) for the execution model, a worked script, correlation, data lifetimes, and pacing examples.

The Script Editor is a structured editor over the JSON DSL. It presents your script as
the DSL's logical sections rather than raw text:

| Section | Purpose |
| --- | --- |
| \`config\` | Target base URL, protocol settings, think time, pacing, error handling, logging, and run logic. |
| \`data_sources\` | The CSV/DAT/file pools your actions draw values from. |
| \`parameters\` | Named generated parameters (counters, timestamps, VUser id, random values). |
| \`init\` | Actions that run once per virtual user before the main loop — logging in, for example. |
| \`actions\` | The main body each virtual user repeats: requests, checks, captures, and control flow. |
| \`teardown\` | Cleanup actions that run once per virtual user at the end. |

This HTTP example illustrates the full structure. Before running it, replace shop.example.com with an approved reachable test service, provide accounts.csv with username and sku columns, and configure the SHOP_PASSWORD project secret. For an example with no data or secret prerequisites, use [Your first test](HELP_CENTER.md#build-and-run-your-first-test).

\`\`\`json
{
  "script": {
    "name": "Checkout_Flow",
    "version": "1.0.0",
    "protocol": "http",
    "config": {
      "base_url": "https://shop.example.com",
      "think_time": { "type": "normal", "mean_ms": 3000, "std_ms": 800 },
      "pacing": { "type": "fixed_interval", "interval_ms": 5000 },
      "http": { "connect_timeout_ms": 10000, "request_timeout_ms": 30000 },
      "run_logic": { "auto_transactions": "per_action" }
    },
    "data_sources": [
      {
        "name": "accounts",
        "type": "csv",
        "path": "accounts.csv",
        "strategy": "unique",
        "first_row_header": true
      }
    ],
    "init": [
      {
        "name": "Login",
        "type": "POST",
        "target": "/api/session",
        "headers": { "Content-Type": "application/json" },
        "body": "{\\"user\\":\\"{{data.accounts.username}}\\",\\"pass\\":\\"{{secret.SHOP_PASSWORD}}\\"}",
        "extractors": [
          { "name": "session_token", "source": "body", "type": "jsonpath", "expression": "$.token" }
        ],
        "assertions": [
          { "type": "status_code", "expected": 200 }
        ]
      }
    ],
    "actions": [
      {
        "name": "Browse_Catalog",
        "type": "GET",
        "target": "/api/products?page={{fn.random(1,20)}}",
        "headers": { "Authorization": "Bearer {{var.session_token}}" },
        "assertions": [
          { "type": "status_code", "expected": 200 },
          { "type": "response_time_ms", "max": 1500 }
        ],
        "think_time_after": true
      },
      {
        "name": "Add_To_Cart",
        "type": "POST",
        "target": "/api/cart/items",
        "headers": {
          "Authorization": "Bearer {{var.session_token}}",
          "Content-Type": "application/json",
          "Idempotency-Key": "{{fn.uuid()}}"
        },
        "body": "{\\"sku\\":\\"{{data.accounts.sku}}\\",\\"qty\\":1}",
        "assertions": [
          { "type": "status_code_range", "min": 200, "max": 299 },
          { "type": "body_contains", "value": "\\"cart_id\\"" }
        ]
      }
    ],
    "teardown": [
      {
        "name": "Logout",
        "type": "DELETE",
        "target": "/api/session",
        "headers": { "Authorization": "Bearer {{var.session_token}}" }
      }
    ]
  }
}
\`\`\`

The editor is driven by an action catalog, so the available action types and their
options come directly from what the runtime supports. Templates and inline validation
help you build correct actions without memorizing the schema. The **DSL Action
Reference** document lists every action type and field, and is regenerated from the
catalog rather than maintained by hand.

### Capturing Values With Extractors

An extractor pulls a value out of a response and stores it in the \`var\` namespace so
later actions can use it as \`{{var.name}}\`.

| Extractor \`type\` | Reads from | Expression is |
| --- | --- | --- |
| \`jsonpath\` (\`json_path\`) | body | A JSONPath, e.g. \`$.data.id\` |
| \`jmespath\` | body | A JMESPath expression |
| \`xpath\` | body | An XPath expression |
| \`css\` | body | A CSS selector |
| \`regex\` | body or headers | A Go/RE2 pattern; capture group 1 wins |
| \`regex_count\` | body | A pattern; stores how many times it matched |
| \`regex_ordinal\` | body | A pattern; stores the Nth match |
| \`boundary\` | body or headers | Left/right boundary text (the LoadRunner-style capture) |
| \`header\` | headers | A header name |
| \`sse_concat\`, \`sse_event\` | body | Server-sent-event streams |

In every protocol, \`jsonpath\` and \`jmespath\` return a selected number exactly as the
response wrote it: an identifier such as \`1234567890123456789\` is not rounded, and
\`1.2300\` stays \`1.2300\`. A JMESPath comparison that would read an integer beyond
9,007,199,254,740,991 fails instead of comparing a rounded value.

Useful extractor options: \`on_miss\` (\`fail\` to fail the request when nothing matches,
\`empty\` to assign an empty string), \`mode: "all"\` to save every match as
\`name_1\`…\`name_N\` plus \`name_count\`, \`save_offset\`/\`save_length\` to trim the value, and
\`convert\` (\`url_encode\`, \`url_decode\`, \`html_decode\`, \`html_url_encode\`).

### Checking Responses With Assertions

HTTP responses outside 200–399 fail by default even without assertions (see the [DSL operator guide](HELP_DSL_OPERATOR_GUIDE.md#correlate-and-check-responses) for the canonical statement). Assertions add checks for expected status, content and timing. HTTP supports:

| Assertion \`type\` | Fields | Passes when |
| --- | --- | --- |
| \`status_code\` | \`expected\` (int, or a reference) | Status equals \`expected\` |
| \`status_code_not\` | \`expected\` (int, or a reference) | Status does not equal \`expected\` |
| \`status_code_range\` | \`min\`, \`max\` | Status falls in the range |
| \`response_time_ms\` | \`max\` | Response time is at or under \`max\` |
| \`body_contains\` | \`value\` | Body contains the substring |
| \`body_not_contains\` | \`value\` | Body does not contain the substring |
| \`header_contains\` | \`value\` (header name), \`expected\` (substring) | The named header contains the substring |
| \`body_regex_capture_equals\` | \`value\` (pattern), \`expected\` | The first capture group equals \`expected\` |

\`expected\` and \`value\` take references, so a status can come from a parameter or a saved value (\`"expected": "{{var.expected_status}}"\`). In the script editor, **Correlation & checks** adds checks by what they test and shows each one's result against the last replay; selecting text in a replayed response makes a check, a saved value, or a value later steps send in place of the recorded one. See the [Script Debugger Guide](SCRIPT_DEBUGGER_GUIDE.md#author-and-debug-workspace).

### Transactions

You can mark explicit multi-step business spans (using \`transaction_start\` /
\`transaction_end\` or imported \`source_transaction\` markers) or let the engine wrap steps
automatically via \`config.run_logic.auto_transactions\`:

- \`none\` (default) — emit no automatic wrappers when the script defines explicit transaction markers; when a script has **no** explicit transaction markers, \`none\` behaves like \`per_iteration\` and emits **one transaction per iteration** (not per action).
- \`per_action\` — wrap every action in its own transaction using that action's \`name\` as the reported transaction label.
- \`per_iteration\` — wrap one pass through \`actions\` as a single iteration transaction (in addition to any explicit markers).

Imported LoadRunner scripts keep their original transaction markers as
\`source_transaction\` actions, which start, end, or annotate named transactions.
Review the converted boundaries and reported measurements before comparing them
with the source run. For a new script without explicit markers, set \`auto_transactions\`
to \`"per_action"\` when you want per-request transaction percentiles and SLA verdicts.

Transactions you mark while recording, and spans you wrap in a transaction in the
editor, use the same marker pair: the call's first argument names the transaction
and the end takes \`LR_AUTO\`, so a failed step inside fails the transaction. An
HTTP script from a recording (an HTTP proxy recording, or the HTTP script generated
from a browser recording) gets the same pair around the requests that started while
the transaction was open, and each of those requests is tagged with it. A note you
add while recording is kept on the next recorded request, after any note you write
on that request itself in its details (a HAR entry's comment does the same).

Per-transaction response-time SLAs live under \`config.transaction_sla\` as a first-class
script runtime setting (\`default_threshold_ms\`, \`default_required_met_pct\` defaulting to
\`95\`, and a per-transaction \`transactions\` map with \`threshold_ms\`, \`required_met_pct\`,
and \`disabled\` opt-out). Set or clear a transaction's SLA directly from the Script Editor's
left-rail outline menu, or override defaults and individual transactions per group or at
scenario scope in **Runtime settings** and the scenario **SLA** panel (group override wins
over scenario override, which wins over script setting, which wins over defaults). Only
transactions that emit samples (\`transaction_start\`/\`transaction_end\`, \`source_transaction\`,
recorded \`http_sequence\` rows, and \`per_action\`/\`per_iteration\` auto transactions) carry
SLAs; **Per step** tagged actions emit no standalone transaction sample. Errored
transactions are excluded from eligible judging and reported separately.

### Control Flow

The engine has real control flow, valid in every protocol:

- \`control_if\` — run \`control.steps\` when a condition holds, \`control.else\` otherwise.
- \`control_loop\` — repeat for a fixed \`count\`, \`for_each\` row of a data source, or
  \`while\` a condition holds. Each pass exposes a 1-based \`{{var.loop_index}}\`.
  \`do_while\` runs the body once before the predicate is first evaluated.
- \`control_break\` and \`control_continue\` — exit or skip a pass of the nearest loop.
- \`control_switch\` — ordered cases; runs the first matching case, or the default
  branch when none match.
- \`control_parallel\` — run two or more named, isolated branches concurrently
  (\`control.concurrency\` defaults to 4, max 16; optional \`fail_fast\`). Variables
  extracted in a branch merge under \`var.parallel.<branch>.*\`.

Conditions accept either the legacy \`left\`/\`op\`/\`right\` form or a CEL \`expr\` over the
\`var\`, \`data\`, and \`env\` namespaces (\`param\` and \`secret\` are not available in \`expr\`).

Other engine actions worth knowing: \`rendezvous\` (hold VUsers until enough have
arrived, then release them together for a true concurrency spike), \`cache_clear\` and
\`cookie_clear\`, \`http_connections_close\`, and \`error_message\`.

### Think Time And Pacing

These two settings are what separate a realistic load model from a denial-of-service
attempt against your own staging environment.

- **Think time** is the pause a simulated human takes *between actions*. Configure it
  under \`config.think_time\` with a \`type\` (fixed, normal, uniform), a \`mean_ms\`, and
  optionally \`std_ms\`, \`min_ms\`, \`max_ms\`, a \`multiplier\`, and a \`limit_ms\` cap. Set
  \`ignore: true\` to skip think times entirely. Individual actions can override it, and
  \`think_time_after: true\` applies it once that action completes.
- **Pacing** governs how often a VUser starts a *new iteration*. \`config.pacing.type\`
  accepts \`none\`, \`fixed_delay\`, \`random_delay\`, \`fixed_interval\`, \`random_interval\`,
  and \`tps\`. Delay modes wait after the iteration ends; interval modes hold a steady
  start-to-start cadence; \`tps\` targets a throughput figure directly.

### Error Handling And Retries

\`config.error_handling\` controls what a VUser does when an action fails: \`max_retries\`
(0–10), \`retry_delay_ms\`, \`retry_backoff\` (\`fixed\` or \`exponential\`), and
\`snapshot_on_error\` to capture the request and response for the report. Use retries
deliberately — a retry that hides a real 500 turns a failed run into a slow one.
\`continue_on_error\` defaults to on; a script that sets it explicitly to \`false\` stops at
the first error (scripts saved from older editor drafts may carry that value without the
author choosing it, and the Author errors section says so), so clear the setting to use
the default.

## Parameterizing And Data

Instead of hard-coding values, use template namespaces so a script behaves like a
real, varied user population. Templates expand in supported string fields at runtime:

- **Runtime & data state**: \`{{run.id}}\` (active run or debug session ID), \`{{var.name}}\` (extractor output, falling back to a named parameter), \`{{param.name}}\` (declared \`parameters\` entry only — including \`vuser_id\` parameters, which resolve a dense \`1..N\` ordinal within each group's script across load generators in closed workloads (open-workload workers keep their sparse worker ID, and live scale-up above the planned count can repeat ordinals), honor \`pad_width\` and \`pad_char\`, and share that ordinal with \`value_for_each_vuser\` and non-unique \`block_size\` allocation), \`{{data.source.column}}\` (current data-source or data-pool row), and \`{{file.name}}\` (file data-source bytes).
- **Secrets & operator environment**: \`{{secret.NAME}}\` resolves application or project secrets (always redacted from UI and run output). \`{{env.KEY}}\` is **default-deny**: it resolves only operator environment keys explicitly listed in \`APEXLOAD_SCRIPT_ENV_ALLOWLIST\` (there is no \`-env\` CLI flag, and cloud/credential names such as \`AWS_*\`, \`AZURE_*\`, \`*SECRET*\`, and \`*TOKEN*\` are unconditionally blocked).
- **Built-in generators (\`{{fn.*}}\` / \`{{fake.*}}\`)**: \`fn.uuid()\`, \`fn.timestamp.unix()\`, \`fn.timestamp.unix_ms()\`, \`fn.timestamp.iso8601()\` (\`fn.timestamp.rfc3339()\`), \`fn.random(min,max)\`, \`fn.random_string(n)\`, and \`fake.email()\`. Put richer synthetic data (names, addresses, order numbers) in a CSV data pool; unknown \`fn.*\` / \`fake.*\` tokens stay unexpanded.
- **Fail-closed safety**: Unresolved \`{{run.*}}\`, \`{{param.*}}\`, \`{{secret.*}}\`, and \`{{file.*}}\` placeholders fail execution rather than transmitting raw templates (unless an operator explicitly sets \`APEXLOAD_ALLOW_UNRESOLVED_SECRETS\` or \`APEXLOAD_ALLOW_UNRESOLVED_FILES\`).

For the complete namespace table, generator signatures, and per-protocol unresolved-variable rules, see the [DSL operator guide](HELP_DSL_OPERATOR_GUIDE.md#choose-data-and-variable-lifetimes).

### Data Sources And Data Pools

A **data source** is declared inside the script; a **data pool** is a project-scoped,
reusable set of rows managed under [Shared assets → Test data](#/shared-assets?section=test-data) and bound to a scenario.
Editors and project admins create data pools and change their rows there; viewers see and
export them.
Both are addressed the same way from a script: \`{{data.name.column}}\`.

A script data source can also **link** a data pool instead of holding rows (type
\`data_pool\`, with the data pool's \`pool_id\`). In the Author page's **Data and parameters**
tab, **Add dataset** offers **New dataset in this script**, **Link a data pool…** and
**Link a live table…**; for a name the script reads but does not hold, open it under **Data
supplied at run time** and choose **Link a data pool** or **Link a live table**. The linked
dataset shows the data pool, its row count, the columns the script reads with their status,
its other columns and its first rows, and Test data lists the script under **Linked by** (a
data pool that a script links cannot be deleted).

A **live table link** (type \`live_table\`) gives the script a live table under the dataset
name: either a **Live table for this run**, seeded from a data pool or starting empty with
the columns you list, or a **Project live table**. Choose what each iteration takes (explicit
table steps, read next, remove next, or lease a work item), what happens when no row is
available and, for a run table, what happens to its rows when the run ends. Names that table
steps use can only be linked to a live table. Runs provision the table; Debug replays an
isolated copy with up to 256 rows sampled from the seed data pool (a project live table's rows
are never read). Saving a link that writes the run's rows back to a data pool, or saves them
as a new one, needs permission to manage data pools, and a script that arrives by import or
GitHub sync never switches that on. An execution plan entry or run can still bind its own
table or data pool under the same name.

A dataset that holds its own rows offers:

- **Move rows to a data pool**: creates a project data pool from the rows and links the
  dataset to it in one step; steps and parameters keep reading it by name.
- **Use a data pool instead**: replaces its rows with an existing data pool. The picker marks
  each data pool **Has every column this script reads** or \`Missing N of M columns\`, from the
  columns it declares; once you choose one, the picker reads it and judges it by what a run
  reads (its declared columns and the columns its active rows carry), and names each column
  it lacks. A missing column blocks the replace, whether or not the data pool has active
  rows, as does one the data pool spells differently; when it has active rows, so does a
  column none of them has a value for. (Past 50,000 stored rows the picker cannot read every
  row, so it blocks nothing and the run decides.) A separate confirm says the script's own
  rows are removed (Undo structural edit restores them) and offers **Export rows as** CSV (or
  the dataset's format) to keep a copy first.

A linked dataset offers **Open data pool**, **Change data pool** (which checks the new data
pool's columns the same way), **Copy into this script**
(copies the data pool's active rows back into the script and stops following it) and
**Delete dataset** (the data pool stays). When the data pool has changed since the link was
saved it says so: **Update columns** saves the columns the data pool now has, and **Use the
new name** takes its new name. A parameter that reads a linked dataset can **Add a column to
this data pool** (editors and project admins). Until rows are filled in, the parameter and
dataset say \`No row has a value for <column> yet. Runs that read it are blocked until rows are
filled in.\`, with **Fill in values** to open the data pool.

Moving rows and adding a column change shared data at once, while the script edit is still
unsaved. A link that is not saved yet says \`This link is not saved yet. Save the script to keep
it; the data pool stays in Test data either way.\`, and leaving the script with unsaved changes
says which data pools you created stay in Test data. A data pool you created while editing
that the script no longer links is offered for **Delete data pool** (beside **Keep it**) when
nothing uses it and nobody changed it since. After an undo, the offer appears at once, in the
same editor. After a discard (leaving the script without saving), it appears the next time you
open a script in this project, unless the page was reloaded in between. Nothing shared is
deleted automatically.

The script then reads the data pool's active rows under its own dataset name and row
strategy, with no scenario needed. A test copies the rows when it is created (a revised copy,
including any group it adds, reuses the same rows). Creating a test is refused when the
compiled script, with its datasets and data pool rows, is larger than a load generator
accepts (\`APEXLOAD_GENERATOR_SCRIPT_CACHE_MAX_BYTES\`, 64 MiB when unset). It is also refused
when the scripts of its groups, with the data pool rows they copy, are together larger than
one load generator holds and the groups could run on the same load generator; pin the groups
to different load generators, raise the limit, or reduce the data. A replay or debug
session reads up to the first 10,000 active rows of each linked data pool when it starts,
within 8 MiB and 2,000,000 values (rows × columns, counting the header, less the values of
the script's own inline datasets) shared equally among the links. A data pool whose first row
has more than 4,096 columns cannot be replayed. The replay warns when it read only part of a
data pool: \`replay
used the first N of M rows\`, a \`for_each\` loop over the dataset that runs only N times, and a
parameter whose \`start_row\` is past the rows read. The replay asks the database for active
rows only, so rows that runs skip (disabled or consumed ones, for example) count toward no
limit, however many are stored ahead of the active ones: a data pool whose first 60,000 rows
are disabled replays from its first active row. Its read stops after 50,000 rows, counting
only active rows and rows whose status the database cannot judge by itself (a status padded
with a tab, say); a replay that reaches that limit with no active row found, while active
rows remain, is refused and says so. The editor's own scan is a different read: to show a
linked data pool's columns and how many active rows it has, it reads up to the first 50,000
stored rows, of any status. When the data pool holds more, the editor says only what those
rows show (\`Not found in the first 50,000 rows\`, \`No value in the first 50,000 rows\`), leaves
the active row count out as unknown, and refuses nothing about the rows or columns from that
partial scan. A link can name only a data pool of the script's own project. Creating a test or starting a replay is refused when the linked data pool must be
chosen again, is missing or archived, has no active rows, or lacks a column the script reads;
a column no row has a value for yet (including one whose cells are all blank) is named as
such. A revised copy and a pre-start parameter edit are judged on the rows the test already
copied, for linked and bound data pools alike; filling the column in then needs a new test.
Saving a script or a scenario is never refused because of a link's data pool.

At run time, a value read from a linked or bound data pool has its leading and trailing white
space (spaces, tabs and line breaks) trimmed, so a value of only spaces reads as empty, and a
CRLF line break inside a value becomes LF, as for every CSV dataset a script holds: the load
engine reads a data pool's rows as CSV. Commas, quotes, tabs and line breaks inside a value
are kept.

Before a replay or debug session starts, its **Checks & readiness** lists each linked dataset
with the data pool it reads, how many active rows (the rows a run reads) it has and which row
a single iteration takes (for example \`Data pool Customer accounts, 1,204 rows, first row for
a single iteration.\`); a link whose data pool is missing, archived, has no active rows or must
be chosen again is listed as a problem and the replay does not start. The editor reads the
data pools again each time **Checks & readiness** opens, on **Recheck** and when Test data
closes. These rows stay in view rather than folding into the passed checks. Once the
controller has judged a link, its verdict replaces the editor's: on **Recheck** (and whenever
the script is validated) it checks that the data pool
is in the project, not archived and has an active row, without reading the rows, and a passing
check keeps the editor's data pool, row count and first-row or random-row note ahead of the
controller's note that the replay reads the first active rows (up to 10,000) when it starts.
When the replay starts, the controller reads the rows; its check then says how many rows the
replay reads, and warns when it read only the first of them (at most 10,000, fewer when the
rows are large).

The controller's verdict on a link, from a **Recheck** or from the last run, stands until the
editor reads the data pools again after it (**Checks & readiness** opens again, or Test data
closes). From then on the editor's newer read of that data pool is shown in its place, with
the problem it lists or clears, until the next **Recheck**: a data pool archived, restored,
emptied or refilled since is neither passed nor refused from the older answer. A link whose
data pool the editor could not read keeps the controller's verdict. A start the controller
refused keeps its own account until the next **Recheck** or start. Whatever the editor shows,
the controller decides when the replay starts.

A scenario that runs the script lists each linked dataset in its Data step review as a
**Data pool** with the data pool's name. An execution plan entry or a run can replace the
link under the same name for its own runs; a scenario cannot.
A binding, like a link, blocks a run while a column the script reads has no value in any row.

A script that arrives from elsewhere (a library pull, a GitHub sync, or an import) keeps a
link whose data pool is in this project. When it updates a script here, a dataset keeps the
data pool that script links. Otherwise a link to another project's data pool is moved to
the one active data pool here with the same name (ignoring case); with none, or several,
it waits to be chosen again in the script editor, and the pull, sync or import says which
scripts need it: each warning names the script and the dataset (for example \`script
"Checkout": dataset "users" links the data pool "Accounts", which this project does not
have; choose its data pool again in the script editor\`). An import lists these warnings
when it saves, and \`apexctl library import\` and \`apexctl bruno import\` print them. A relinked
dataset records the data pool's declared columns plus the columns of the active rows among
its first 1,000 rows. Archiving data pools from the Application repository says first how
many scripts that link them stop running. Removing a column from a data pool that scripts
link asks first and names them: a script that reads the column is already refused (no row has
a value for it), and once the column is gone only removing it from the script, or adding the
column back, fixes that.

For API clients: \`GET /api/v1/data-pools/{id}?run_columns=true\` also returns \`run_columns\`,
what a run reads of the data pool (its columns, the columns no active row fills, its active
row count and whether the scan reached its last row). \`POST /api/v1/data-pools\` accepts a
client-chosen \`id\`, so a retried create makes the data pool once (\`409\` with code
\`data_pool_id_exists\` when the id is taken). \`DELETE /api/v1/data-pools/{id}\` and the rows
import accept \`if_updated_at\`, \`if_rows_revision\` and \`if_columns\` (a JSON array): the change
applies only while the data pool is as the client read it, else \`409\` with code
\`data_pool_changed\`. A delete refused because a scenario binds the data pool or a script
links it answers \`409\` with code \`data_pool_in_use\`.

When a binding's alias equals a script data source's name (compared case-insensitively),
the binding replaces that source for the run, linked data pools included. The save or run is refused when the script
source is a \`file\` source or when a \`file\` parameter reads a column the bound table lacks.
The run's **Inputs** view marks the alias \`replaces the script's data pool\` when the script
source it replaces is a linked data pool, and \`replaces the script's data source\` otherwise.
Data source names, binding aliases, and parameter \`data_source\` references are unique and
matched case-insensitively.

The \`strategy\` field decides how VUsers walk the rows:

- \`sequential\` — each VUser takes the next row in order, wrapping at the end.
- \`random\` — each access picks a row at random.
- \`unique\` — selects a row by VUser within its assigned data partition; wraps if
  users outnumber available rows, so exclusive accounts require enough rows.
- \`pop\` (**Each row once**) — each row is used once; when the rows run out an
  iteration that needs a row fails, and scenario validation flags a load model that draws
  more rows than the data pool holds.

Rows can be overridden per execution-plan entry. A run receives an immutable, read-only
snapshot of the selected rows; execution does not update or consume rows in the shared
data pool, so a rerun sees exactly the same data.

A data pool's rows are a table with one column per parameter, in the order of the file
they were imported from. Edit a cell and press Enter, or move to another cell, to
save it; each cell saves as its own row update, so another person's edits to other
cells of the row are kept. If someone changed the row first, the list reloads and
your value stays in the cell until you press Enter to save it over theirs or Escape
to drop it. Type in the last line to add a row, or paste rows copied from a
spreadsheet there: when the pasted first line names the columns, values go to those
columns. Paste adds nothing if values would fall past the last column, or if the
pasted header names a column the data pool doesn't have, so add those columns first.
**Add column** adds a parameter; rows leave it unset until filled in. Column names
use letters, numbers, underscores and hyphens, so scripts can reference them as
\`{{data.alias.column}}\`. Once every row is loaded, columns no row sets are listed
above the table, each with a **Remove** button.
A dash marks a cell the row doesn't set. **Show row details** adds each row's status,
version and last update, and rows that runs skip (consumed, disabled and the like)
say so beside their number. CSV export writes the columns in the same order.

A scenario's Data step (**Test data**) is a read-only review of the data its scripts read;
data is set up in each script. A summary counts the datasets by kind (script files, data
pools, live tables, names nothing supplies, and issues), and each dataset is one row, issues
first: a **Script file** the script holds, a **Data pool** a script links, a **Live table
for this run** or **Project live table** a script links, or **Not supplied** (a name the
scripts read that nothing supplies; an execution plan entry or a run can still supply it).
A data pool several scripts link is one row that lists every use. Opening a row shows which
groups and scripts use it, the columns they read and what else is available, how rows are
chosen, the parameters that read it (values are not shown; they are edited in **Run
settings › Parameters**), and, for live tables, the profile, seed and options. **Edit in
script editor** opens the script on that dataset and comes back to the scenario; **Edit in
Test data** (**Open in Test data** without data-pool management permission) opens the data
pool or project live table over the builder. The review refreshes when you come back.
A script file's or data pool's rows are behind **Rows — values may contain sensitive test
data** and load only when opened: a script file's rows search and sort in the browser, a data
pool's on the server, a page at a time (sorted rows stop at row 10,000; narrow the search to
see more). With four or more datasets, a search box, kind and group filters and **Issues
only** narrow the list. Broken data never blocks **Next** or saving the scenario; on Review
it blocks **Save and configure run** until it is fixed (**Fix in script editor**).

Most scripts need no table steps: a binding can read, remove or lease a row every
iteration. For producers, conditional updates and lease flows, the script editor's
**Insert** dialog lists table operations by what they do (**Read the next row**,
**Update a row**, **Lease a row**…), each with a result name no other step uses and
safe defaults: a read takes the first row without changing it, and an empty table fails
the step until you choose to skip. (Whether a failed step ends the iteration is the
run's error setting: with continue on error, later steps still run.) An operation that needs a work
queue or shared columns says so, and says when the alias is bound to the other kind.
Four linked workflows insert steps already wired together and leave selected the step
your own steps go beside, so **+ Add Action** puts them there: **Publish work**,
**Read and update** (the update checks the version the read saw), **Remove and
process**, and **Lease, process, acknowledge**. In **Read and update** and **Lease,
process, acknowledge** the update or acknowledgment sits in a block that runs only when
a row was got (**When the row was read**, **When a row was leased**), and your steps go
in that block before it. A failed iteration leaves the lease to expire, and the row is
delivered again. A block you save from selected steps keeps its links,
and inserting it again gives its table steps new result names. The **Data and parameters** tab
organizes **Parameters**, **Datasets** (inline CSV/DAT/JSONL/file assets and project data pool
links), and **Data a scenario supplies** (each alias with its columns, table
steps, whether it expects a row each iteration, and which saved scenarios bind it, or "Bind in
a scenario before running").

The replay debugger's isolated live tables can be edited as tables, one per alias, or
as JSON; use JSON to rename a table or change its behavior. **Create tables from this
script** adds a table for each alias the script's table steps use, with their columns.

### Parameter Overrides

A scenario group, execution plan entry, or run request can carry sparse per-field overrides
for a named script parameter (\`parameter_overrides\`): unnamed fields keep the script's
definition. Overrides merge in order — script, then scenario group, then execution plan
entry, then run request (**New run**) — with later layers winning per field. Identity and
algorithm fields (\`name\`, \`type\`, \`scope\`, \`scope_id\`, \`random_algorithm\`) cannot be
overridden. The scenario builder (**Run settings › Parameters**) does not repoint a
parameter to another dataset or column; execution plan entries and runs can. A scenario
override that already repoints one (saved through the API or before this rule) still
applies and shows locked in the dialog; **Reset** clears it.
Overriding a parameter missing from the script warns when saving the scenario
and fails when starting a run; credential-shaped names and literal credential values are
refused as in the script editor. For an already queued run, **Edit inputs** opens the
queued-run inputs dialog (**Save to run**), which edits full parameter lists separately.

### Secrets

Application and project secrets back the \`{{secret.NAME}}\` namespace. Manage
project defaults and shared application credentials in [Shared assets → Secrets](#/shared-assets?section=secrets),
choosing the project or one of its applications.
Scripts assigned to one application can use the same secret name. A managed run uses
the application selected for that run, even if a script is assigned elsewhere; direct
validation, replay, and debugging use the script's library application assignment.
An application value overrides a project value of the same name. Unassigned scripts
use project secrets. Rotating a secret changes its value for the next execution of
each affected script; a running test keeps the value pinned at its start, including
after continuity recovery. The UI shows metadata, status, and the effective scope,
never the values. Secret writes require an authorized human action: editors and
project admins add project secrets (from Project secrets, the script editor's
Configure secrets, or an import's credential setup), and project admins rotate them;
viewers see the inventory and what uses each secret.
A secret can also carry **bound values**: named values that belong with it but are not
secret themselves, such as the user name for a password, a domain or a client ID. Add
them under **Bound values** when you create the secret, or later with **Edit bound
values** (editors can do both; changing the secret value itself still takes **Rotate**,
where an admin can also change bound values in the same step). A script reads one as
\`{{secret.NAME:field}}\`, for example \`{{secret.CRM_LOGIN:username}}\` next to
\`{{secret.CRM_LOGIN}}\` for the password, and the reference picker lists them. A bound
value comes from the same project or application secret that supplies the password: an
application override that lacks a bound value does not fall back to the project's, so add
it to the override too (**Override in application** copies the project's bound values
into the form). Bound values are plain text: they are listed in Shared assets and shown in
run evidence and the debugger, so names that look like credentials (\`password\`, \`token\`,
\`api_key\`) are refused; store those as secrets of their own. For the same reason,
creating or rotating a secret refuses a bound value that is the same as the secret
value. A run that reads a bound
value the secret does not have is blocked before it starts and names it.
Imports name each secret after its field or variable: a Bruno collection uses the
name alone (\`PASSWORD\`, \`X_API_KEY\`), and other formats put the format or the request
in front (\`POSTMAN_AUTHORIZATION\`). A second credential in the same import that wants
the same name is numbered (\`_2\`).
A script from an older import can reference a name ending in a hashed identity; the
editor's Secret bindings, Author Problems and Checks, and the script library show it by
its readable name, with the exact name in the details or on hover. Shared assets lists
exact names.
Values resolved through \`{{secret.NAME}}\` from the project secret store are always hidden
from logs, snapshots, failure samples, reports, and run archives during replay, debugging,
shakeout, and test runs. Credentials written in an imported or authored script are not
secrets: they are redacted from run evidence only when **Redact script credentials in run
evidence** (\`log.redact_run_evidence\`) is on, and the setting is off by default. Turning it
on also scrubs sensitive headers, cookies, and tokens the script sends by name and shape;
it never changes the script itself. The interactive debugger shows script values whatever
the setting says and hides only secret-store values. Credential-like values passed with
\`apexctl --env\` are treated like script values. Moving literal credentials into
application or project secrets (\`{{secret.NAME}}\`) is the way to keep a value hidden
everywhere, and also gives you centralized rotation and separate secret administration.
A group or scenario log override that does not set \`log.redact_run_evidence\` keeps the
script's (or scenario's) choice; only an explicit off turns it off. The setting never fails
a run: when a script carries more credential values than the redaction matcher holds (about
100,000 values or 16 MB of them), the run proceeds without redacting those script values,
secret-store values stay redacted, and the run says so. Once the run starts an affected
group, Command Center shows a note on the run that names the groups ("Run-evidence redaction
of script values was not applied for ...") and says secret-store values remain redacted. The
note stays on the run after it ends, on the controller that ran it, until that controller
restarts. The run report lists a redaction warning for those groups (local and distributed
runs), and a replay or a pre-run shakeout returns the same warning.

A credential typed into a group, scenario, run or debug override is stored as a run secret
and is hidden like a project secret. Because a screenshot or a raw browser HAR cannot be
scrubbed, a browser group whose run holds a project secret or such a run secret keeps no
screenshots and records no browser HAR; the results carry the warnings
\`browser_screenshot_unavailable_runtime_secrets\` and
\`browser_har_unavailable_har_runtime_secrets\` once per browser context. The run report's
browser section lists them under "Browser evidence withheld" with how many sessions reported
each. The override editor notes this under each credential field.

## Validating And Replaying

Before you run a script at scale, prove it works for a single user.

1. **Validate** checks the script's structure, action fields, assertions, and settings
   without executing anything. It runs the same validation the runtime applies at
   admission. Launch separately checks current permissions, capacity, secrets, runner capabilities and governance; validation does not guarantee admission.
2. **Debug > Run a single iteration** replays the script once, interactively, through the
   controller's replay engine. The same **Debug** menu also offers **Run N iterations**,
   **Run to breakpoint**, and **Run in step mode**; see the
   [Script Debugger Guide](SCRIPT_DEBUGGER_GUIDE.md).

The replay debugger gives you:

- **Breakpoints** on a phase and action index, including structured control-flow leaves
  such as \`loop[0]\`, \`then[0]\`, or \`requests[1]\`. Debug's left sidebar is the Author
  outline with a breakpoint dot in each step's gutter: click the dot, double-click the
  step, or press \`F9\` (or \`Cmd/Ctrl\` + \`B\`) on the focused step. An open sequence starts with **All requests**, which sets or
  clears a breakpoint on every request. Each step shows whether it passed, failed or is
  running, and the bottom dock's **Timeline** lists every execution, loop passes included.
  The **Parameters** section below the outline (collapsed by default in Debug) opens a parameter's uses and captured values.
- **Stepping** in three modes:
  - \`into\` — run one leaf action, then pause.
  - \`over\` — run through the current container or sub-request scope, then pause before
    the next action outside it.
  - \`loop_end\` — run to the end of the nearest enclosing loop, then pause after it.
- **Break on failure**, which pauses immediately after a failed action so you can
  inspect the request, response, variables, condition evidence, and logs before
  deciding to resume, step, or stop.
- **Log level** (\`trace\`, \`debug\`, \`info\`, \`warn\`, \`error\`) and a session export in
  JSON or raw text.
- For browser scripts, captured screenshots, DOM, console, network, and Core Web
  Vitals as evidence.

Script Editor keys: \`Cmd/Ctrl\` + \`S\` saves, \`F5\` starts or resumes replay,
\`Shift\` + \`F5\` stops, \`F10\` steps into, \`F11\` steps over a block, \`Shift\` + \`F11\` finishes the current loop,
\`F9\` or \`Cmd/Ctrl\` + \`B\` toggles a breakpoint, and \`Escape\` closes the panel. The breakpoint goes on
the outline row with keyboard focus; otherwise on the step whose evidence is open in Debug, or the
step selected in the outline (in any phase, or a request or step inside a block).

Before a run, Debug's **Problems** tab lists what refuses one under **Blocking replay (N)**: each
blocked step offers **Select in Author**, which opens it on its repair, and **Delete blocked action**,
which removes the step from the draft (a step inside a sequence or block is removed on its own;
\`Cmd/Ctrl\` + \`Z\` restores it).

Validate first, replay second, then promote the script into a scenario.

## Recording And Correlation

If you would rather capture a real flow than write one by hand, use **Recording Studio**. The studio organizes recording into three stages — **Setup**, **Capture**, and **Review** — with a three-way **Recording method** toggle:

- **Browser actions**: Records clicks, form fills, navigations, and transactions directly in Chromium alongside a side-car HAR for optional HTTP companion conversion.
- **HTTP proxy (advanced)**: Captures traffic through the controller's HTTP proxy when your workstation or target network can reach it.
- **Phone or tablet**: Captures mobile app or browser traffic through a paired workstation **Recording Agent** on the same Wi-Fi network.

Beside the main workspace, a collapsible companion panel (**Help & context**) provides three tabs:

- **Details**: Read-only inspection of whichever captured step (including masked secret values, ranked selector candidates, and replay verification status) or proxy request row you select, without leaving your place in the capture or review list.
- **Help**: Stage- and method-specific guidance plus deeper notes, defaults, and trade-offs whenever you click a \`?\` help popover next to a complex option (**HTTP script level**, **Non-HTML resources**, **Scrub sensitive credentials**, **Disable HTTP/3 (QUIC)**, **Start signed in**, **Split into one script per transaction**, or **Verify in a visible browser**).
- **Configured**: A live summary of the target destination folder, active **Recording profile**, merged **Include hosts** and **Exclude hosts** rules (showing profile versus form contributions), and capture/conversion choices.

### Setup, profiles, and pre-start options

In the **Setup** stage:

- Choose a project **Recording profile** or click **Manage profiles** to edit profiles in a modal dialog without leaving Recording Studio.
- Set a session name (or **Capture name** in **Phone or tablet**), host filters (**Include hosts** in **Browser actions** and **HTTP proxy (advanced)** and **Record only these hosts** in **Phone or tablet** merge with active profile rules under **Include hosts** in **Configured**; **Exclude hosts** in **Browser actions** and **HTTP proxy (advanced)** merges with profile exclusions under **Exclude hosts** in **Configured**), and — in **Browser actions** — the **Initial section** (**Init**, **Main**, or **Teardown**) before starting.
- In browser mode, expand **Advanced options** to enable **Scrub sensitive credentials and headers**, toggle **Disable HTTP/3 (QUIC) in the recorded browser** (keeping browser traffic on HTTP/1.1 or HTTP/2 for clean capture), or choose a snapshot under **Start signed in** from an earlier **Save login state**. When the controller needs a workstation browser, Recording Agent pairing appears under **Record from your workstation**.

The **Recording Agent** is a loopback-only local bridge that lets the dashboard drive a browser on your own machine, which is what you want whenever the controller runs remotely or cannot launch a headed browser:

1. Install the \`apexload-record-agent\` package from the dashboard's **Download the APEX Load Recording Agent** link.
2. Open **Recording Studio** in the dashboard.
3. Copy the generated terminal command and paste it into Terminal (PowerShell on Windows) in the folder you extracted the agent into. The command starts with \`./apexload-record-agent\`, or \`.\\apexload-record-agent.exe\` on Windows, because that folder is usually not on \`PATH\`.
4. When the agent asks, paste the pairing token shown under the command. The token never appears in the command or its process arguments, and the agent does not print it back.
5. Click **Connect**. The studio checks that the agent answers, then pairs with it.

The studio keeps the pairing token for the browser tab, so an agent started with it still pairs after the page reloads; **Regenerate token** replaces it. If the agent was restarted or the connection expired, click **Connect** to pair again.

When the controller cannot open a browser itself (a hosted or Kubernetes controller, or one without a display), Recording Studio leads with these steps under **Record from your workstation**; the controller's own reason is under **Details for administrators**. **HTTP proxy** recording is offered only when your browser can reach the controller's recording proxy: a hosted controller's proxy is off in production, and a proxy that listens on the controller's loopback address serves only a browser on that host. The proxy also records public addresses only, unless an administrator sets \`APEXLOAD_RECORDER_ALLOW_PRIVATE_TARGETS=true\`; requests it blocks are counted on the live recording.

The agent binds to \`127.0.0.1\` on a high port and does not normally need admin rights, though locked-down workstations may need IT approval to run a signed binary, launch browser automation, or allow private-network access from the dashboard origin to loopback.

Select **Phone or tablet** under **Recording method** to capture a device's apps through the Recording Agent on a workstation on the device's network. After pairing the agent, choose the workstation's network address and click **Start device capture**: the agent's recording proxy listens there (port 8888) with a fresh password only while the capture runs, and the studio shows the server, port, username and password (revealed on demand with **Show password**), a QR code for the device's setup page, and the steps for iOS:

1. Scan the QR code with the device's camera (or open the setup page), tap
   **Download the certificate**, then **Allow**.
2. In **Settings › General › VPN & Device Management**, install **APEX Load
   Recording Proxy CA**.
3. In **Settings › General › About › Certificate Trust Settings**, turn on full
   trust for it.
4. In **Settings › Wi-Fi**, tap **ⓘ** beside the network, then **Configure Proxy ›
   Manual**: the server and port shown, **Authentication** on, and the username and
   password shown.
5. Use the app, naming each step with **Start transaction** and **End transaction**.

The studio counts the requests recorded from the device, and those the host filter
left out or the proxy refused. The proxy refuses private-network addresses unless
\`APEXLOAD_RECORDER_ALLOW_PRIVATE_TARGETS=true\` is set where the agent runs; set it to
capture an app that calls intranet hosts. If port 8888 is taken, the capture listens
on another free port, which the studio shows. **Stop capture** stops the proxy listening (set the
device's **Configure Proxy** back to **Off**); **Convert to script** shows the steps,
and **Save to script library** saves the script here. The recording profile selected in
the studio applies to the capture as to any proxy recording: its host filters, capture
limit and cookie capture while recording, and its code generation (background request
paths, correlation) in the conversion. The agent keeps its certificate
authority in your user configuration folder (or \`APEXLOAD_RECORDER_CA_DIR\`), so a
device trusts it once. Android apps trust user certificates only when the app allows
it, so most Android apps cannot be captured this way.

While an HTTP proxy recording runs, as when you capture a phone app or simulator
through the proxy, name each step as you perform it: **Start transaction** with a
name, **End transaction** when the step is done, and **Add note** for anything to
remember. A transaction still open when you stop the recording ends there, and the
stop message names it.

A converted recording models the traffic an app keeps up in the background. A
request it repeats on a timer becomes a background conversation: a poll for each run
of a request repeated at a steady interval (no more than 30 seconds apart), and a
long-poll for one re-issued as soon as its held response returns. Calls the app makes
without waiting for them, such as its logging and analytics, are sent as background
requests, outside transaction times. The recording profile's **Background request
paths** name them; by default they are the Salesforce Mobile SDK's analytics upload
and the \`nebulaLogger\` and \`analyticsEvent\` calls. LoadRunner script imports apply
the same default paths.

A compressed upload, such as the Mobile SDK's gzip analytics upload, converts to its
readable body. Replay compresses it again and labels it with \`Content-Encoding\`, as
LoadRunner's \`ContentEncoding\` does, so correlation and parameters reach the values
inside it. Only gzip and deflate are compressed; a LoadRunner step with another
\`ContentEncoding\` stays gated for review.

A recorded Salesforce Mobile SDK sign-in (the app trading an authorization code at
\`/services/oauth2/token\` for its session) runs in init, as a LoadRunner script signs
in: each virtual user signs in once, and every iteration reuses its Bearer token.
The login form reads the \`salesforce_users\` data source, which gives each virtual
user its own row. It holds the recorded user; add a \`username,password\` row for every
virtual user, each a perf user exempt from identity verification (with fewer rows
than virtual users, users share a row). Type the values as on the login page, unless
the conversion says the file keeps them URL-encoded (when the login form also carries
correlated values). Recorded traffic that cannot run at load is gated for review:
failed sign-in attempts, a password reset request and identity verification (such as
an SMS code). If the recording approves the app on the OAuth approval page, every
sign-in posts that approval. To sign in without it, pre-authorize the perf users in
the connected app (Admin approved users are pre-authorized) and record the sign-in
again; the authorization code comes from the approval's response, so removing that
step alone breaks the sign-in. A transaction marked across the sign-in moves to init
whole, so mark the sign-in as its own transaction. The sign-in stays in the
iteration, and the conversion says why, when a transaction marked during sign-in
never ends or a background conversation started during sign-in runs on after it.
HAR imports treat a Mobile SDK sign-in the same way.

### Review workspace, conversion, and saving

Finished recordings of browser and proxy methods are listed under **Recent recordings**, newest first. While **Capture** is active, **Recording profile** and **Recent recordings** stay hidden; in **Browser actions**, the session launch form also stays hidden while a recording is open until you close it with **Dismiss** or **Discard recording**. Recording Studio reopens with the method you used last.

- **Tabbed review workspace**: Browser and HTTP proxy recordings organize post-capture inspection into **Review** (draft preview and save-time **Script name**), **Captured steps** or **Captured requests**, **Credentials**, **Data & parameters** (**Apply selected**), and **Diagnostics** (plus **Salesforce HTTP draft** when Salesforce-family traffic is present). Device captures in **Phone or tablet** use the pre-capture **Capture name** and present **Review**, **Credentials**, **Data & parameters**, and **Diagnostics**, saving via **Save to script library**. Blocking issues jump directly to the tab that needs attention.
- **Browser conversion and verification**: Choose whether to **Split into one script per transaction**, optionally generate a companion HTTP script at URL- or HTML-level (**HTTP script level**), click **Preview conversion** to inspect outputs and correlations, verify the script (**Verify in a visible browser on your computer** appears when the Recording Agent is connected), and then click **Save unverified draft** or **Save verified draft** (or **Open in Visual Editor**, returning with **Back to recording review** if needed).
- **Convert to script** turns an HTTP proxy recording into a draft and shows it for review before anything is saved: each step with its method, target, transaction, think time, checks and extracts, the correlations found, and how many requests you excluded. Click **Save to script library** to save it, or open it in Visual Editor from there.
- **Save login state** on a stopped browser recording keeps its cookies and storage on the controller (or on the Recording Agent). Choose it later under **Advanced options** › **Start signed in** to begin a new recording already signed in. Saved states expire after 24 hours.
- A selected **recording profile** shows the effective host filters and defaults in the companion **Configured** tab: on an HTTP proxy recording profile hosts are merged with the hosts you type; on a browser recording they filter the HTTP script converted from it.
- A browser recording loads a page only where you did: a URL you typed, or a link
  that opened a new page. A single-page app such as Salesforce Lightning changes its
  URL inside the page as you move through it; those changes are not loaded again,
  since the replayed clicks make the app change them, and loading the URL would
  reload the app. Validation warns about a step that loads a Lightning page in the
  middle of a browser script, as older recordings and hand edits can.
- On a Lightning page, the recorder ranks the ids Lightning generates for its
  components last, and prefers titles, button names and accessible names. Its CSS and
  XPath selectors match visible elements only, since Lightning keeps hidden copies of
  earlier pages in the document. A selector that matched several visible elements when
  you recorded is ranked last.
- On a Salesforce Lightning page, each browser step records the Aura actions it sent:
  an Apex call by its class and method, any other action by its descriptor, with the
  time of the request that carried it and the state its response gave. Only names are
  kept, never what the actions sent or got back. The run report's **Browser metrics**
  section lists each transaction's actions, most time first. When a run has both browser
  observers and HTTP load groups, its **Aura parity** table compares each transaction's
  Aura calls in the browsers with those the HTTP scripts send, flagging actions the HTTP
  scripts send more or less often than real browsers do (Lightning caches and re-batches
  some calls).
- A browser recording keeps the version of the browser it ran in. A browser session whose
  browser's major version differs from it, or from the one the bundled Playwright driver
  was tested with, says so in its first step's evidence, and the run report's **Browser
  Metrics** section lists each mismatch.
- A browser recording that starts by signing in to Salesforce (the login page and any
  identity verification) puts those steps in init, tagged \`salesforce_auth\`, so each
  virtual user signs in once. A recording split at transactions keeps them where you
  recorded them, since each split script is one transaction. A verification code is
  masked like a password and cannot replay: exempt the perf users from identity
  verification. Before running more than one observer, give each its own user, since
  every one would sign in as the recorded user. An observer whose session signs its
  browser in (a storage-state pool or \`salesforce_jwt\`) skips the recorded sign-in, and
  any transaction marked around only it, and opens the page the recording reached after
  signing in instead of the sign-in page; Verify does the same.
- A browser recording keeps a HAR of its traffic of up to 100 MB. Excluded hosts are
  removed before response bodies count toward that limit. Past it, the HAR still
  keeps every request and leaves out response bodies, images and media first, and
  the recording warns that checks and correlations cannot use those responses.

Once you have a recording:

- **Replay** the captured flow with self-healing selectors that tolerate small UI
  changes.
- **Correlation** finds the dynamic values (tokens, session IDs, view state) that must
  be captured from one response and replayed in the next request. Plain words and
  short settings are not correlated. A value is replaced only where it stands on its
  own, never inside a host name or a longer identifier. Only a high-confidence
  correlation fails the step when its value is missing; a less certain one falls back
  to the recorded value. A browser recording's **Preview conversion** lists the HTTP
  output's correlations. **Correlation Diagnose** lets you review what was detected
  and see the evidence. To reuse the
  rules, open **Shared assets** › **Correlation rules**, discover a ruleset from the
  recorded script, then preview and apply it to other scripts.
- **Parameterization review** suggests which recorded literals should become data-pool
  or template values, so the script drives varied data instead of one fixed path.
  **Generated values** are identifiers and time stamps a client makes up per request,
  such as trace and message IDs, regenerated each iteration instead of replayed. An ID
  that every request records with its own value (\`X-Request-Id\`) becomes one parameter
  that is new each time it is sent.

The result is an executable script you refine in the Script Editor just like a
hand-authored one — and you should refine it. A raw recording replays one person's
exact session; a good script replays a population.

## Importing Existing Scripts

If you already have tests in another tool, import them instead of rewriting. Open the
**Scripts** page and use the import drop zone. Every importer leaves out
operating-system and version-control files from an archive or a picked folder
(\`.DS_Store\`, a \`__MACOSX\` folder of \`._\` files, \`.git\`), so they never count as
script content. A header HTTP cannot send as recorded (a quote, a line break or a pasted
curl fragment in its name or value) is left out of the request, which is held for
review; the import review and the editor's Author Problems name the header and what is
wrong with it, so you can correct it in the source and import again (a Bruno collection
instead offers to trim or remove it at review). Plaintext credentials, cookies, session
identifiers, anti-forgery headers, and trace headers present in the imported artifact are
preserved directly in the converted DSL; credential review lists operator-supplied
credentials (authorization headers, API and subscription keys, auth tokens, passwords) so
you can optionally bind them to \`{{secret.NAME}}\` project secrets during import or later in
the editor. Runtime replay and test execution always hide \`{{secret.NAME}}\` values in
outputs and logs; literal credentials kept in the script are redacted only when
\`log.redact_run_evidence\` is on (see [Parameters, data & secrets](#parameterizing-and-data)). An input the source references but never
supplies (**Required runtime inputs** under the review's data substitutions) takes one value
for every user, a column of a data pool each virtual user reads its own row of
(\`{{data.alias.column}}\`; link the data pool in the script editor), or a value generated
each iteration (a UUID, the current time or random digits); the script records the choice.
An unset input that looks like a credential (a token, key, password, or secret) supports all
four supply modes — **One value for every user**, **A project secret** (\`{{secret.NAME}}\`,
named after the input and numbered when the project already holds that name, so it never
sends another credential's value unasked; add the secret under Project secrets before a
run), **A different value per user, from a data pool**, or **A value generated each
iteration** — and stays unsupplied until you choose.
Cookies, session identifiers, anti-forgery tokens, and trace IDs are ordinary inputs.
Importing the same source again lists, under **Imported before**, each script an earlier
import saved and offers to update it as a new version (it keeps its name and folder, and its
reference key moves to the next version) or create a copy. A source that declares its identity (a Postman collection, an OpenAPI,
AsyncAPI or RAML title, a WSDL service, a JMeter test plan with its thread groups, a
LoadRunner project) updates by default; one matched only by its file name (a HAR or
another sample, a k6 or DevWeb script) or by a default name a tool generated (such as
VuGen's WebHttpHtml1 or springdoc's OpenAPI definition) defaults to a copy. A script changed in APEX since its import is flagged, because updating
replaces those changes (its goals and runtime policy stay), and each unset input starts
from how the updated scripts supplied it. A bulk LoadRunner save holds an archive with such
a script until you choose update or copy in its review. A JMeter re-import that updates every
script creates no new scenario: the scenarios that use those scripts run the new versions.
After a save, every importer offers **Debug** on the first saved script
and **Create a scenario** from the saved scripts (a project scenario draft with a group
per script, named after the source), or **Open scenario** when the import already made
one, as JMeter does from its thread groups. A new folder for the saved scripts starts
named after the source file (a JMeter plan, a specification, a sample or one LoadRunner
archive) unless the project already has that folder. A JMeter plan whose scripts still need review
before they can run cannot save that scenario yet: the review offers **Save the scripts
without the scenario**, and you create the scenario from them once they are resolved.

| Source | Category | Typical outcome |
| --- | --- | --- |
| OpenAPI / Swagger | Contracts & collections | Executable API draft |
| Postman collection | Contracts & collections | Executable API draft |
| Bruno collection | Contracts & collections | Converts supported HTTP requests, folder hierarchies, and Bruno environment inputs into native HTTP DSL scripts with re-import version updates and readable secret bindings (Bruno Runner is retired). See [Import fidelity and repairs](IMPORT_FIDELITY_AND_REPAIRS.md#bruno-native-http-import) |
| WSDL / SOAP | Contracts & collections | Executable SOAP draft |
| AsyncAPI / Kafka | Contracts & collections | Messaging draft |
| RAML / Anypoint | Contracts & collections | API draft |
| HAR traffic (Salesforce traffic is auto-detected) | Traffic & samples | Executable HTTP DSL after auth and data review; a native Salesforce draft when detected |
| Recorder export / Playwright codegen | Traffic & samples | Executable browser script |
| Request / response sample | Traffic & samples | Executable single-request draft |
| LoadRunner script archive | Legacy & tool exports | Depends on the source protocol — see below |
| JMeter test plan | Legacy & tool exports | Executable |
| Akamai CloudTest Export | Legacy & tool exports | Review draft: Clip scripts and Composition scenarios need fixtures |
| k6 script | Legacy & tool exports | Executable (a constrained HTTP subset) |
| DevWeb source | Legacy & tool exports | Executable |
| Event Hubs capture | Messaging & cloud artifacts | Messaging draft |
| Broker config | Messaging & cloud artifacts | Messaging draft |
| Oracle E-Business / Siebel | Reviews (assesses the source; creates no script) | Review draft |

Every import runs through a guided **review** flow rather than dumping a script on you.
It shows warnings, statistics, the detected protocol, and any sections that need a
human decision. Each imported script lands in one of four modes:

| Mode | Meaning | What to do |
| --- | --- | --- |
| \`executable\` | Converts straight to a runnable script | Review the warnings, then validate and replay |
| \`review_only\` | Preserved faithfully, but a human must decide how it should run | Work through the flagged fragments in the review panel |
| \`external_runner_required\` | Needs an external execution path; import support alone does not provide a runner | Check [Capabilities & limitations](HELP_CENTER.md#check-current-capabilities). Java VUser has a governed runner; SAP GUI has no standard runtime and Oracle NCA requires an approved bridge |
| \`unsupported\` | Nothing in the source maps to an executable action | Re-author, or import a different artifact |

The review flow reports back a promotion status — \`ready_for_validation\`,
\`ready_with_warnings\`, \`review_required\`, \`external_runner_required\`, or \`unsupported\` —
together with the next action for each one. Map source values, confirm secret bindings,
and save the reviewed draft.

After a save, **Debug** opens the first saved script in Debug, ready to run one
iteration against a controlled target. A Bruno collection's review also offers
**Create a scenario from these scripts**: a project scenario draft with a group per
saved script, each with one virtual user, opened in the Scenario Builder to shape the
load. Save keeps it a draft until it is complete, with a load model chosen and every
script ready, then saves it as a scenario. When many scripts were saved, each still
opens from **Open a saved script in Visual Editor**.

Coverage for the big legacy sources is documented and evidence-backed rather than
claimed: see the [LoadRunner Coverage](LOADRUNNER_COVERAGE.md) reference (Web functions, Java \`lr\` functions, TruClient steps, Java Vuser imports) for exactly which
functions convert, which are no-ops, and which are preserved for review.

### Capturing Optimal HAR Files For Comparison And DSL Conversion

In single-page applications such as Salesforce Lightning, static JavaScript, CSS, font,
and media bundles account for 90–95% of raw HAR byte size, while HTML bootstrap
documents and XHR/Fetch API calls typically total under 5 MB. On the HAR import screen
(**Scripts** › **Import scripts** › **HAR Traffic**), click **HAR capture guide** at any
time for an in-app checklist of the browser DevTools settings below.

| Browser DevTools setting | Recommended state | Why it matters for 2-HAR comparison and DSL conversion |
| --- | --- | --- |
| \`Preserve log\` (Network toolbar) | Checked | Retains multi-hop sign-in and sign-out redirect chains (\`302\` → \`frontdoor.jsp\` → \`VFLoginFlow\` → \`/one/one.app\`) across full-page navigations. |
| \`Allow to generate HAR (with sensitive data)\` (\`Settings ⚙ → Preferences → Network\`, Chrome/Edge 130+) | Checked | Click-and-hold the Network export arrow and choose \`Export HAR (with sensitive data)…\` (Firefox: right-click → \`Save All As HAR\`). Preserves \`Cookie\`, \`Set-Cookie\` (\`__Host-ERIC_*\`, \`sid\`), and \`Authorization\` headers for correlation verification and unredacted DSL conversion. On import, captured values stay in the converted DSL by default, and the review optionally lets you bind credentials to project secrets. Populating new project secrets directly from captured values requires the **Allow source secret migration** admin setting (off by default) and an **Inspect & review** import, not **Validate Only**. |
| Separate Incognito / InPrivate windows | Two independent sessions | Close the first private window completely before recording the second capture so each recording starts unauthenticated with distinct session tokens, CSRF nonces, and Aura context values, and without browser-extension noise. |
| \`Clear network log\` before submitting sign-in | Clear after login page loads | Load the login URL first, let initial static framework bundles finish downloading, clear the network log, and then submit credentials. Drops pre-login static bundle bloat while keeping the complete authentication \`POST\` and redirect chain. |
| \`Disable cache\` (Network toolbar) | Unchecked | Dynamic HTML documents and XHR/Fetch API calls (\`Cache-Control: no-store\`) still record full wire payloads while immutable versioned JS/CSS bundles are served from browser cache instead of re-downloading tens of megabytes per navigation. |
| Stop recording (\`Ctrl+E\` / \`Cmd+E\`) before export | Wait 2–3 s, then stop | Let in-flight XHR/Fetch requests finish before stopping the capture. Exporting while a \`POST\` or \`sendBeacon\` request is still pending writes \`Content-Length > 0\` with an empty \`postData.text\` (\`har_request_body_not_exported\` replay blocker). |
| \`Capture screenshots\` (Network settings) | Unchecked | Prevents base64-encoded filmstrip frames from inflating the exported HAR file. |

Keep two browser DevTools caveats in mind:

- In Chrome and Edge, the Network filter bar (\`Fetch/XHR\`, \`Doc\`) filters only the
  on-screen table; \`Export HAR\` still writes all recorded entries.
- Never use \`Copy → Copy all listed as HAR\`. Clipboard HAR exports omit response bodies
  (\`response.content.text\`), preventing correlation extractors from finding
  server-produced tokens.

To shrink an already-recorded large HAR by 85–95% without losing correlation evidence:

- **Upload as \`.zip\`:** Both primary and comparison HAR dropzones accept \`.zip\`
  archives directly, typically reducing the upload by 80–90% with zero data loss. The
  300 MB import limit applies to the HAR itself, decompressed from the \`.zip\`, so zipping
  speeds up the upload but does not admit a capture over 300 MB; slim it (below) first.
  You can drag two \`.har\` or \`.zip\` files onto the dropzone at once to populate both
  primary and comparison slots together.
- **Optional CLI slimming (\`jq\`):** Strip response body text *only* from static asset
  entries (\`script\`, \`stylesheet\`, \`image\`, \`font\`, \`media\`) while preserving every HTML
  document (\`auraConfig\`, sign-in redirects), XHR/Fetch request and response body,
  cookie, header, and timing:

\`\`\`bash
jq '(.log.entries[] | select(._resourceType == "script" or ._resourceType == "stylesheet" or ._resourceType == "image" or ._resourceType == "font" or ._resourceType == "media") | .response.content.text) |= ""' raw.har > slim.har
\`\`\`

### Comparing Two Salesforce HAR Captures

Supplying a second HAR recorded from an independent session of the same journey turns
HAR import into a two-capture correlation analysis:

1. **Semantic Aura pairing and classification:** Salesforce Lightning dispatches batches
   of \`/aura\` \`POST\` requests concurrently, so arrival order and \`r=\` query counters vary
   between runs. APEX Load pairs requests across the two captures by semantic Aura
   signature (\`Controller.method\`, including Apex \`classname.method\` on
   \`ApexActionController.execute\`) and classifies differing values into server-correlated
   tokens (backed by a captured upstream response), client-generated nonces or counters,
   and operator/data-pool inputs. Inspect and adjust these bindings in Correlation
   Studio under **Review** and **Data & parameters**.
2. **Desktop and Mobile SDK lifecycle hoisting:** Desktop sign-in chains (login \`POST\` →
   \`/secur/frontdoor.jsp\` → \`contentDoor\` / \`VFLoginFlow\` \`/visualforce/recsession\` →
   \`/one/one.app\`) are hoisted into \`init\` alongside a \`salesforce_users\` CSV data
   source (\`username\` and \`password\`), while trailing \`/secur/logout.jsp\`
   requests move into \`teardown\`. Client telemetry filtering (\`InstrumentationBeacon\`
   and \`o11y\` beacons) is on by default for every HAR and Salesforce import, whatever
   the traffic, unless static assets are included or you turn it off. Step transactions
   are on by default only when Salesforce traffic is detected, Salesforce handling is
   not disabled, and the capture's timestamps advance; they are skipped when the
   recording already marks its own transactions. Recorded concurrency grouping has the
   same defaults and also needs Salesforce-native replay. Each can be set explicitly in
   the import options.
3. **Live-replay Aura token cookies (\`eikoocnekot\`):** When \`/one/one.app\` declares
   \`auraConfig.eikoocnekot\` (\`__Host-ERIC_*\`) and the browser omitted that \`Set-Cookie\`
   header from a sanitized HAR export, APEX Load wires a redirect-aware cookie extractor
   and reports an honest preflight warning noting that the cookie is expected from the
   live server at replay rather than proven in the static capture.
4. **Resolving unexported request bodies and editing Aura envelopes:** If an in-flight
   request was exported without its \`POST\` payload (\`har_request_body_not_exported\`),
   choose **Exclude action from draft** during import review to remove non-essential
   beacons cleanly, or open the draft in Author and choose **Delete step** or supply the
   payload and click **Mark body supplied & clear blocker** (both wait until unapplied
   Script JSON edits are applied or reset). Select any \`/aura\` step in
   Author (**Aura envelope**) to edit decoded \`message.actions[]\` cards, parameters,
   \`aura.context\`, and \`aura.token\` without manually URL-decoding the form body.
   Parameters and context JSON you have typed but not applied count as unsaved changes:
   **Save script** writes them into the body, invalid JSON blocks the save until it is
   fixed or discarded, and edits made against a body that later changed (a raw edit or
   undo) must be discarded rather than being applied to it. In
   Debug, the request's **Aura envelope** and **Raw form body** tabs show the body as it
   was sent, with runtime values resolved; they are read-only, so edit the authored body
   in Author (**Edit this action**). The code editors indent on Tab; press Esc, then Tab
   to leave one, or turn on **Tab moves focus** in its toolbar.

## Building A Scenario

A script says what one user does; a **scenario** says how many users do it, for how
long, and under what conditions. Build scenarios from the **Scenarios** page.

The scenario builder has five steps. **Start** takes the scenario's name and its script
groups, one row per group (an empty draft can instead copy a saved scenario).
**Model & shape** picks the load model: choosing Fixed VUsers or Stepped Ramp selects
its recommended variant, another variant can be picked instead, and **Next** moves on.
Goal-Driven asks for its targets in a sizing dialog, and Traffic Profile for its
demand source. **Run settings** has one row of tabs for target load, ramp pattern, run
phases, advanced settings (with the scenario's transaction SLAs and
[metric SLAs](#metric-slas)), the browser and script runtime, parameters (per-group
parameter overrides), monitoring (the scenario's monitor bindings), and generator
assignment;
then come **Data** (**Test data**) and **Review**. Every step it has
been through is marked done, and **Save scenario** is on every step. The builder
warns, without stopping you, when another scenario already has the name you type.

The **Data** step reviews the data the scripts read (see [Test data in a scenario](#parameterizing-and-data));
a scenario sets up no data of its own. Per-group parameter overrides (**Edit** and
**Reset**) are made in **Run settings › Parameters**, which can change a parameter's values
and selection policy but not the dataset or column it reads (change that in the script
editor).

There is one Save. A complete scenario saves to the project's scenarios. Anything
not complete yet (no load model chosen, no name, a group without a script, a blocked
script or setting) saves as a **draft** in the project, and the notice says what is
still missing. A draft is not a scenario, so no run, plan or schedule can use it. The
library lists drafts above the scenarios, with who saved each and when; **Continue**
opens one in the builder, and its next Save updates it (or, once complete, saves it as
a scenario and removes the draft). An unfinished edit of a saved scenario becomes a
draft of changes, and the scenario keeps its saved version meanwhile. Drafts are
visible to the whole project, so one with inline credentials is refused: use
project-secret references. Work you have not saved yet is also kept in this browser,
which offers it back after a reload.

A Traffic Profile replays production demand from a CSV or XLSX file, a Prometheus
query or OpenSearch. After a file's first analysis the builder picks the timestamp
column and the numeric workload columns (never response-time columns), which you
can change. Then each group chooses the series it follows: a group named like a
series follows it, a single series goes to every group, and a group set to none
keeps its own load. Leave **Test duration** blank to replay at the source's own
length, which the field shows. On **Run settings**, the profile is the throughput
target: the panel shows its peak, replay length, scale and source, with the VUser
limits and guardrails the controller keeps, and no target to enter. Picking another
load model or source drops the profile. **New run** labels these scenarios
**Traffic Profile** and shows their peak.

The scenario library has one row of controls: search, **Source**, and **Filters**,
which hold the archive state and the application and release filters (it shows how
many are set). Each row's action is **New run**; **More** holds **View runs** (or
click the row), **Edit**, which opens the scenario at Start, **Edit run settings** and
**Review data**, which open it at those steps, and the rest. The **Workload** column
names each scenario's load model, and a name two scenarios share is marked
**Duplicate name** with each one's reference beside it.

A scenario brings together:

- **Groups** — each group runs one script with its own VUser count, ramp-up, ramp-down,
  and optional iteration cap. Use multiple groups to model a realistic mix, for example
  80% browse and 20% checkout. A new group starts at 5 VUsers, the Fixed VUsers
  default, and a browser group at 2, since each browser VUser runs its own browser. A
  group's \`role\` distinguishes a normal **load** group from an **observer** group
  (shown as **Observer canary**, and offered only for browser and Appium scripts) —
  an experience canary, a real browser or device, that measures what a real user sees
  while the load groups generate the pressure.
- **Load model** — total VUsers, ramp pattern, and duration. Multi-stage groups let you
  express step loads (ramp to 100, hold, ramp to 300, hold) rather than a single slope.
  The load chart draws the plan as the engine runs it, one VUser at a time: a ramp-up
  starts the first VUser at once and the rest evenly through the ramp, a ramp stage
  adds its VUsers in equal steps with the first one interval in, and at the end of the
  duration each group stops its VUsers evenly through its ramp-down. The scenario
  builder, New run, Command Center and the run's results draw the same chart on
  elapsed time; during and after a run, the observed VUsers are drawn over it.
- **Runtime settings** — per-group options such as think time, pacing, network
  simulation, and IP spoofing (a pool of source IPs so the run presents many client
  addresses). The scenario defaults and each group also set environment variables
  (under Target & identity; names are case-sensitive, and a credential value is
  stored as a project secret) and redaction rules (under Errors, logging &
  diagnostics; they apply on top of the project's rules). A browser group overrides
  its Playwright locale, timezone, storage state, HTTP credentials, proxy, HAR capture
  and diagnostics there too; its geolocation, client certificates and observer
  sessions, like every script's run blocks, are edited on the script. A queued run's
  settings dialog changes neither environment variables nor redaction rules. Run logic
  blocks show here read-only; edit them in the script's Run logic
  (see [scope decisions](RUNTIME_SETTINGS_PARITY.md#run-logic-blocks-are-edited-in-the-script)).
- **Placement** — which generators, regions, or load zones run each group, including
  weighted distribution across zones.
- **Application and release** — the scenario is assigned to the workspace's application
  and release; change it with **Change application/releases…** in the scenario library.
- **Shakeout** and **Resource baseline windows** — whether the run first proves the
  scripts with a canary, and whether it captures an idle resource baseline before load
  starts.

### Metric SLAs

A transaction SLA judges response times. A **metric SLA** judges another measurement
of the run against a limit: **Route latency** (the network probes a run makes to each
endpoint it targets: latency, jitter, the DNS, connect, TLS and first-byte phases, and
the probe success rate), a **Monitored metric** (a series from an attached
Prometheus, Dynatrace or Elastic source, or a host metric from a collector pack) or a
**Device** metric (what a device observer reports about the phone or tablet it drives:
app crashes, memory, CPU, battery and janky frames; see
[Device SLAs, baselines and gates](#device-slas-baselines-and-gates)). Each
one reads as a sentence, such as "Average route latency at most 100 ms": a statistic
(**Average**, **Minimum** or **Maximum**), the metric, a comparison, a limit with its
unit, and what a breach does (**Fail the run** or **Warning only**).

Metric SLAs are judged once, when the run ends, from the evidence the run archived.
They never raise an alert and never stop a run; live alerts and automatic stops are
set in [Alert & stop policies](#/settings?setting=thresholds).

They come in two layers:

- **System defaults** are set once for the whole deployment in
  [Settings → Metric SLAs](#/settings?setting=metric-slas). A default applies to every
  run where the metric is reported in the default's unit, in every project.
- A **scenario** edits its own under **Run settings › Advanced settings**, in **Metric
  SLAs**, after the transaction SLAs. For each system default choose **Use default**,
  **Override** (which changes only the comparison, the limit and what a breach does) or
  **Off**. Under **Scenario metric SLAs**, **Add metric SLA** adds one that belongs to
  the scenario: it judges **Any attached monitor** that reports the metric, or one
  monitor you pick. The Monitoring tab says how many metric SLAs judge the scenario's
  monitors and links back here.

A metric with more than one series (one per probed endpoint, host or label set) is
judged series by series, and one breaching series breaches the SLA. **Filters** narrow
which series are judged: each filter is a name and a value, and a series is judged
when it carries every filter (it may carry other labels too). With no filters, every
series of the metric is judged. Under **Evidence and window**, **Minimum coverage (%)**
is how much of the judged window must have samples (95% unless you change it), and
**Start offset (s)** skips the ramp and **End offset (s)** stops judging before the run
ends. Both are seconds from the start of load, so the end offset must be greater than
the start offset; without one, the window runs to the end of the run.

Each row says what to expect before you run. A system default whose metric no attached
monitor declares or reports in its unit is **Not applicable** to the scenario and is
ignored. A scenario's own
SLA is stricter: when nothing will report its metric, the row says no evidence is
expected, and a **Fail the run** SLA the run cannot judge makes that run
**Inconclusive**. A scenario SLA pinned to a monitor that is not attached, or a
monitored-metric SLA in a project with run monitoring off, stops the run from
starting. These hints use the scenario's saved monitor bindings, so save a change to
the bindings before relying on them.

Route latency is measured by the controller. A distributed run, whose load comes from
separate generators, records no route latency probes today, so route latency SLAs are
not applicable to it: a system default is ignored, and a scenario's own SLA is not
evaluated (Inconclusive when it is set to fail the run).

The monitoring criteria a scenario had before metric SLAs are kept as they were and
shown under **Provider-pinned metric SLAs**. A pinned SLA names one source and one
exact series, and can use what only the provider can compute: a total, a single
exact-window value, or required sample freshness. **Add provider-pinned SLA** adds
another; for everything else, add a scenario metric SLA.

**New run** shows the same **Metric SLAs** editor under **Monitoring for this run**,
where the scenario's own list is headed **Metric SLAs for this run**. What you change
there applies to that run only: changed rows are marked **Changed for this run**, and
**Reset to scenario settings** undoes them. The **Create queued run** and **Create
revised queued run** dialogs have the editor too, for that one run, without the
change marks or the reset. A run's metric SLAs are fixed when it starts:
editing the defaults or the scenario afterwards does not change a run that has
started or finished, and a re-run picks up the current ones.

### Measuring A Real Device Under Load

A **device observer** times what a person on a real phone or tablet sees while the
HTTP groups supply the load. It is a script with the **Mobile device (Appium)**
protocol, run as its own group of one virtual user, usually with a **Start offset**
so it begins once the load has ramped up. The device's session opens when its group starts, after the start offset, while the
load runs; the load does not wait for it. The opening time comes out of this group's
run time only: an iPad that takes 3 minutes to open in a 5-minute peak leaves 2 minutes
to measure, and the first start on a real iPad can take up to 10. Give the group time
for both. A device that cannot open does not stop the load: the report names its group,
device SLAs end **Inconclusive**, and a run with no other group fails. Two kinds of group
can still fail the whole run: an arrival-rate group, and a group of several devices without
a [device list](#several-devices-in-one-group) that initializes **At once** (**Init/teardown once per group** in the scenario
builder). Its transactions
appear in the run's
report next to the load's, by group.

A group of one device takes no load stages. Its device runs from the start offset to the
end of the run, also under a load shape. If the group has stages, a run leaves them out and a runtime settings warning says so. The saved scenario keeps them for when the group runs more devices; **Remove its stages** in the scenario builder deletes them. The group always initializes for its own VUser: the scenario
builder calls this **Initialization scope** › **Init/teardown per VUser**, and the group
settings of a run call it **Initialization** › **At runtime**. The other choice (**Init/teardown
once per group**, or **At once**) is not offered for it, and a saved test that has it runs
without it. This is about
an Appium group of one VUser without a device list. An arrival-rate group, and the stages of
a load group in a goal-oriented run, stay as they are.

One group can also measure several devices at
once: see [Several devices in one group](#several-devices-in-one-group).

#### Start here: measure an iPad app

Six steps, in this order. APEX's iPad support has been checked on a simulated iPad only,
never on a real one.

1. Check [where APEX Load runs](#where-does-apex-load-run). It decides how you do the rest.
2. [Prepare the Mac](#the-mac-once) and [the iPad](#each-ipad-once).
3. [Run the first session](#the-first-session) with a script of two steps.
4. On every step that waits for the backend, name the next screen's element: see
   [Timing on an iPad](#timing-on-an-ipad).
5. Add the script to a load scenario as a group of its own (role **Observer canary**, one
   VUser) with a **Start offset**. If the run must pass or fail on the iPad, choose gates:
   [Device SLAs, baselines and gates](#device-slas-baselines-and-gates).
6. [Compare the iPad with and without load](#compare-an-ipad-with-and-without-load).

The times, failures and stops of a run are in the run report's **Device** area.

For an iPad, Runtime settings › Target & identity starts with **iPad setup**: Appium server
URL, device provider, iPad UDID, App bundle ID, **Keep the app signed in**, **Record the
device screen** and, for a real iPad on your own Appium server, **Signing (real iPad)**.
Entering the UDID sets the provider to Local when none is set, and entering a team ID fills
in the signing identity. The other settings are under **Advanced** in each group. While
**Capabilities (JSON)** does not parse, the fields that write there are off.

In the script's Runtime settings, set the Appium server (Runtime settings › Target &
identity) and the capabilities that name the device and the app (for an iPad, the setup
fields; otherwise Runtime settings › Protocol behavior & session):

- a device cloud's WebDriver hub, with its credentials as project-secret
  references, such as \`https://{{secret.CLOUD_USER}}:{{secret.CLOUD_KEY}}@hub.example.com/wd/hub\`;
  the cloud's own capabilities (such as its device group) go in the capabilities.
  For BrowserStack App Automate and Kobiton, choose the cloud under **Device
  provider** and set the device, OS version and session name in **Device cloud
  options**. Both are built from the clouds' public documentation and have not
  been run on a live account yet; see
  [Device provider capabilities](guides/DEVICE_PROVIDER_CAPABILITIES.md);
- or Appium on a Mac, driving a real iPad connected to it or, for development, an iOS
  simulator (\`http://127.0.0.1:4723\`, \`appium:automationName\` \`XCUITest\`, and the
  \`appium:udid\` of the iPad or simulator). iPad support has been checked on a simulated
  iPad only, never on a real one: see [Held iPads](#held-ipads).

**Name the app build.** So that a run says which build it measured, fill in the app
fields next to the provider (\`config.appium.app\`):

- **App reference**: \`bs://…\` or \`kobiton-store:…\` for an app the cloud already has,
  or a path or URL the Appium server can read. An app the capabilities name wins over
  it. To compare two builds, name the app here and not in the capabilities: the
  capabilities are part of the test setup, so a baseline comparison of two runs whose
  capabilities name different apps gives no regression verdict. On an iPad,
  \`appium:noReset\` true keeps the installed app: a new build named here is not installed.
- **App file** (BrowserStack and Kobiton only): an \`.apk\` or \`.ipa\` of up to 256 MB.
  APEX keeps it with the project's import files. When a run, shakeout, replay or debug
  session starts, the controller sends it to the cloud the script names, and nowhere
  else. A run sends a file once for each cloud account, however many devices and groups
  use it. If the cloud refuses the file, the run fails before any load starts and shows
  the cloud's message. A run with a script shakeout uploads first: it stays **Pending**
  with the reason \`waiting for the app upload\` and starts on its own when the upload is
  done, while other runs go on. If that upload fails, the run goes to **Shakeout review**
  like a failed shakeout, and a scheduled run shows that on its schedule. Replays, debug sessions and calibrations in the editor share
  one upload of the same file for an hour. If it takes longer than about two minutes, a
  replay or calibration says the app is still being uploaded: try again in a moment. A
  debug session waits and shows the upload in its log. Set a reference or a file, not
  both. For any other provider, use a reference. Uploads have not been run on a live
  account yet. You can go on editing while a file uploads, on any tab;
  keep the script open until the upload ends. Leaving the script before that asks
  first. If the file can no longer be added to the script, for example because the
  Source tab has edits you have not applied, a message says so.
- **App ID**: the bundle ID or package name. App launches and crash detection use it
  when neither the step nor the capabilities name an app. On an iPad it does not open the
  app: enter **App bundle ID** in **iPad setup**, or begin with an app launch step.
  Otherwise the session starts on the Home screen, and on your own Appium server APEX warns
  in the script check and at launch.
- **App version** and **App build**: shown only when neither the cloud nor the device
  says which version ran. Choosing another file clears them, and so does
  **Remove file**: fill them in after you choose the file.

The report's **Device experience** section names each device's app ID, version and
build, and where they came from: the cloud's session details, the Android device itself
(local provider), a real iPad (local and generic providers), or the script. When devices ran different builds of one app, the
report says so. A virtual user that opened many builds, over many sessions, may have
more than the report keeps; the report then says that some builds are missing. It says
the same when the run's session records could not be read.
A CI job can test a fresh build without editing the script: see
[Test a fresh app build](CICD_INTEGRATION.md#test-a-fresh-app-build).

The generator that runs the observer group opens the session, so it must reach the
Appium server: a device cloud's hub from anywhere with internet access, Appium on a
Mac only from a controller or generator on that Mac (or an address the generator can
reach). A project's runtime target policy applies to the Appium server too.

The steps wait for an element and act on it: **appium_tap**, **appium_type** and
**appium_wait** (optionally for some text), each finding its element by accessibility
id unless \`params.using\` names another locator (\`-ios predicate string\`, \`xpath\`, and
others). **appium_activate_app** and **appium_terminate_app** start and close the
app, **appium_launch_app** measures a cold or warm app launch (see [App launch
timing](#app-launch-timing) below), **appium_execute** runs an Appium mobile command such as \`mobile: swipe\`, and
**appium_screenshot** keeps a screenshot. Mark each journey step with **Start
transaction** and **End transaction** steps, as in any script. Each virtual user
opens its Appium session at init (a device cloud may take minutes to allocate the
device; the session timeout allows three by default) and closes it at teardown.
Appium does not generate load: give the group one virtual user per device. A
[device list](#several-devices-in-one-group) sets that count for you.

Set the group's **Role** to **Observer canary**. A new group that uses an Appium
script starts that way, with one virtual user. A stepped ramp or closed-VUser model
runs an observer group at its own size along the model's timing, winding down with any
ramp-down (a group of one device runs to the end of the run instead): the model's load numbers size only the load groups. Under such a model an
observer keeps the size it had when it became an observer. An observer group keeps its size while goal-based scaling resizes the load groups, so the
device is never added or dropped mid-run. A traffic profile resizes every group it maps,
so leave observer groups out of its mappings; the launch check warns when it maps one.
Observer groups are capped at five virtual users, or 20 when the group's script uses
Appium. An Appium group left as a load group still runs, but the launch check warns when
the test's goal scaling or traffic profile could resize it, since each virtual user it
gains or loses opens or closes a device session.

A step that finds its element waits for it to be ready too: an element that is on
screen but still opening, covered, or redrawn is tried again until the step's element
timeout runs out.

#### How device steps are timed

A step's time is what the person sees: a tap ends when
the next screen is ready, not when the Appium server answers. An app launch is timed
that way when it names its **Next screen's element** (\`params.ready\`, with
\`params.ready_using\` for its locator); otherwise it is timed as
before, since launching an app already in front changes nothing on screen. Name
the element that shows the next screen in **Next screen's element**, and the step ends when it appears;
otherwise it ends when the screen has changed from the one before the step and then
stops changing for the stable window (500 ms by default; the time counted runs to the
first moment the final screen showed, not to the end of the window). A tap that leaves the
screen exactly as it was while it waits on a slow backend is not counted as settled: if
the screen has not changed when the step's element wait runs out, the step fails as a
timeout. Any visible change counts as the next screen, though: a button the tap
disables, an inline "Signing in…" label, a field gaining focus or a box being ticked.
So for any tap that waits on a backend, name the element of the screen after it in
**Next screen's element**. Set \`params.settle: none\` on a tap that leaves the screen as it is (a tap on
the selected tab), or it fails after its whole wait. A loading spinner is not the next screen
when APEX can recognize it: an Android \`ProgressBar\` reporting 0 (or an empty level), or
an iOS activity indicator that is turning (one left on screen after it stopped, with the
value 0 or the label "Progress halted", is not loading). Other loading animations (a pull-to-refresh circle, a Lottie animation, a
skeleton shimmer, a Flutter indicator) look like a still screen in the page source and
settle the step; fill in **Next screen's element** on those screens. With a recognized spinner, the step
runs until the screen after it. That may be the same screen again, and is timed as a successful step whether it was a
refresh, a failed request shown only in a message, or a background indicator; name an
element only the expected screen has in **Next screen's element** to tell them apart. A progress
bar showing a level, such as a storage bar, is part of the screen like any other
content, so a page-load bar that pauses for the stable window settles the step there;
fill in **Next screen's element** for such screens too. A
screen that never stops changing (a carousel, an animation) fails the step as a
timeout, which a step retry does not repeat, since the tap was carried out; nor does
it repeat a tap that was sent but got no answer, which the device may have carried
out. A step
with a short wait of its own (\`params.timeout_ms\`) still gets the stable window plus a
second for its screen. In **Next screen's element**, name an element only the next screen has:
on Android one already on the old screen is found at once, and on an iPad the step is not
timed (see [Timing on an iPad](#timing-on-an-ipad) below). The Appium server's round trip, measured at the start of each
iteration, is subtracted, so a distant device cloud does not make the app look slower.
Finding the element and confirming the screen is overhead and is left out of the step
and of any transaction around it, in load runs and debug runs alike. Typing and mobile
commands are timed as before unless they set \`params.settle\` or name a **Next screen's
element** (which times them until it is found); waits,
screenshots and closing the app always time the whole step. Choosing the Appium
protocol for a script in the script editor makes each step its own transaction
(**Automatic transaction wrapping: Per action**, under Runtime settings › Run logic &
pacing; scenarios and runs call it **Auto transactions**), so each step's time is reported
on its own. A new script shows **None** there until you choose a value, and Appium changes that to **Per
action**; a value that you chose yourself is kept. To go without per-step transactions, set
**None** after you chose Appium. A
script created any other way (through the API, an import, AI authoring or \`apexctl\`)
does not get this: set \`config.run_logic.auto_transactions\` to \`"per_action"\` in it
yourself; otherwise its only transactions are the iteration and any you mark, so no
step's perceived time is judged on its own. Runtime settings › Protocol behavior & session › **Step timing** changes
the default: **Do not time a screen (the whole step)** restores the earlier timing. Each settled
step's evidence (\`device_step\`) shows the perceived time, the server's command time,
the round trip subtracted and the timing's resolution. A stable step whose screen could
not be read before its tap, even on a second try, is marked \`baseline_unavailable\`: the
check that the screen changed was skipped, so the step may have settled on the old
screen, and its time is unverified (on an iPad it is not timed at all). A step timed to its next screen, including a step
whose tap was carried out but whose screen never came, carries the dimension
\`device_transition: true\`, as does a transaction block containing one such step; a block
containing two or more carries \`device_transition: multiple\`. A step that failed before
its tap was sent (its element never found) or whose tap the server refused is not
marked. On Android, the driver's
wait for the app to go idle is switched off while the screen is watched (it would add
its quiet time to every step) and put back afterwards. On an iPad the driver's waits for
a still app are switched off the same way. With the
**Screenshots** probe, anything that moves on its own (a blinking cursor in a focused
field, the status-bar clock) counts as a change and can keep the screen from ever
settling: prefer the page source, or name the next screen's element. Device steps inside a
parallel block keep their overhead in the transaction around the block, and that
transaction is not marked a transition. Every Appium
script with a tap, or any timing setting, needs generators that advertise
\`device_timing_v1\`, so one run never mixes the two timings. A script judged by the
built-in 2-second target below also needs generators that advertise
\`device_transition_sla_v1\`, so every generator judges its transitions the same way.

#### Timing on an iPad

What differs from Android on an iOS session (XCUITest):

- **Fill in Next screen's element (\`params.ready\`) on every step that waits on the
  backend.** Use the accessibility id of an element that shows the backend's data, such as
  the first result row, not the screen's title: a title often shows before the data does. The locator must match one
  element only. A short name such as "General" can match a heading as well as the row
  you mean.
- **The old screen is never the next screen.** Without **Next screen's element**, a step whose
  screen is the same as before the tap fails when its wait runs out ("the screen is the
  same as before the tap"), also when something else showed for a moment in between,
  such as a highlighted row. A refresh that brings back the same list passes when a
  loading indicator was seen, with the **Screenshots** probe too: APEX then asks the
  driver whether an indicator is turning. When the list comes back so fast that no
  indicator is seen, the step fails too: name something that changes in **Next screen's
  element**, such as a time stamp, or set **When the step ends** to **Do not time a
  screen** (\`params.settle: none\`). If APEX could not read the screen
  before the tap, the step passes but is not timed.
- **A screen that was already there is not timed.** APEX looks for the **Next screen's
  element** before the command, outside the step's time. If it is there, APEX looks again
  half a second later, since a screen that is just sliding away still has its elements.
  A look that got no answer, or did not find it, is repeated once. If a look gets no answer
  twice, the step is timed only
  when a look after the command finds the element missing, and otherwise counts as
  already there.
  If both looks find it, the step passes but has no UI time: its detail says "Not timed:
  its screen was already there", and the run report counts it in the **Screen already there**
  column of **Step timings**. No response-time target judges it, not the built-in one and not one of your
  own, nor does a transaction rule on the duration, and a baseline comparison leaves its
  time out. The same goes for a transaction block that contains such a step, since its
  time leaves that screen out, for a step whose screen could not be read before the
  command, and for a step whose screen the freeze check may have hidden (**It changes your numbers** in [App stopped or frozen on an iPad](#app-stopped-or-frozen-on-an-ipad)), except
  that its detail does not say "already there". Without per-step transactions, the iteration
  holding such a step is not timed either. All carry \`device_transition: not_timed\`. Tables,
  charts and exports count such a run as an attempt, but leave its time out of every
  average and percentile. A step, or an interval of a chart, without a timed run has no
  response time: it shows a gap or **Not timed**, never the time its command took. A
  launch measured with **appium_launch_app** is always timed. **appium_activate_app**
  with **Next screen's element** follows the rule above: when the app is already in front and shows
  that element, the step is not timed. Use **appium_launch_app** to measure launches.
- **A tap tried again** reads the old screen twice. If the two reads differ, the step is not
  timed.
- **The time ends when the next screen appears, not when its animation is over.** iOS slides
  a new screen in for about a third of a second, and its elements can be found from the
  start of the slide. With **Next screen's element**, on a simulator, the slide had begun about 0.2
  seconds before the time that APEX reports and ended about 0.1 seconds after it. A step
  that waits for a still screen instead (\`stable\`) ended about 0.2 seconds after the slide.
- **The first look can come late.** When the first look after the command already finds
  the element, the step's detail says so: the screen may have come sooner than the UI
  time says. The timing's resolution tells by how much at most.
- **Waits for a still app.** The driver waits for the app to stop moving, up to 10
  seconds before a command and again after it. On a screen with an endless animation a
  tap took 10 to 20 seconds in our simulator tests. APEX switches these waits off around
  each timed command and puts them back afterwards. A step's times can still include them
  when the server does not let APEX change the setting, and when the step is timed by its
  command only (typing, mobile commands, \`params.settle: none\`). Such a step's detail
  says so, and the run report's **Device experience** section names the warning
  \`appium_idle_wait_included\`. Do not compare those times with runs without it. When
  the setting could not be changed and the command used up the step's wait, the step
  still has at least 4 seconds after the command to show its next screen. Ask the
  provider of the Appium server or device cloud to allow the \`waitForIdleTimeout\` and
  \`animationCoolOffTimeout\` settings, and fill in **Next screen's element** on a
  step that changes the screen.
- **A quick result reads slower than it is.** On a simulator a tap command took about 0.35
  seconds even with the waits off, and APEX can look at the screen only after it. A result
  that showed 0.2 seconds after the tap was sent was reported at 0.4 seconds. One that came
  after the tap command had ended was typically reported less than 0.1 seconds late. No
  time was too early, but on a busy Mac single steps were up to 2.5 seconds late. APEX does
  not subtract the tap command's own time (only the Appium server's round trip),
  because it can only guess the amount on your device. Compare runs, builds and load levels
  with each other, not with a stopwatch.

These figures come from the iPad simulator, see
[Settle timing accuracy](PROTOCOL_SUPPORT.md#settle-timing-accuracy). A real iPad has not
been measured yet.

#### The built-in 2-second target

With no response-time SLA of your own, every screen
change of an Appium script is judged against 2 seconds: each transaction marked
\`device_transition: true\` meets the target when its perceived time is 2,000 ms or
less, and the transaction passes when at least 95% of its successful samples do. The
results appear with your other transaction SLAs (live, in the run's SLA table and in
the report) with the source **builtin**, and the run setup lists the rule as **Each
device transition / Built-in (Appium)**. Only transitions are judged: the iteration
transaction, a step that did not settle on a screen (a wait, a screenshot, a launch
without \`params.ready\`) is never counted, nor is a transaction block spanning several
screen changes (\`device_transition: multiple\`): its time is several screens, not one,
so give the block a target of its own to judge it, and a failed transition is left out of the
share as with any transaction SLA, so the target needs nothing written in the script. It judges one transaction per step only when the script has
per-step transactions (**Auto transactions: per action**, the default for new Appium
scripts) or transaction blocks around its steps; an older script with neither has only
its iteration transaction, and the built-in judges nothing: no SLA row appears, the
live view and the charts show no SLA line, and the run's verdict is **Not assessed** rather than
inconclusive. The run setup then shows, in place of the built-in row, a note that the
group has no per-step transactions and to set **Auto transactions** to **Per action**.
While a run with per-step transactions is under way, the live SLA line starts with the
first judged transition. For a CI run with **require SLA**, the built-in counts as the script's SLA when the run is accepted, but a run in which it judges nothing still ends \`MISSING_SLA\`. A run that relies on the built-in and has per-step transactions or transaction blocks waits for its run report for the SLA answer, and reports its SLA as incomplete if that report is never written.

- **Turn it off or replace it** by setting a default target of your own
  (\`config.transaction_sla.default_threshold_ms\` in the script, or a scenario or group
  runtime-settings override, or the scenario's transaction SLA): an authored default
  replaces the built-in everywhere and judges every named transaction, as for any other
  protocol, except, on an iPad, a sample that was not timed (see [Timing on an
  iPad](#timing-on-an-ipad)). To leave one step out, disable it:
  \`config.transaction_sla.transactions["Open cart"].disabled: true\`. Clearing the
  default target in a scenario or group override (the field listed with no value)
  does not turn the built-in off: it removes an authored default, so the built-in
  applies again. Authoring a default or disabling a transaction are the ways to stop it.
- **A slow launch.** Launching an app commonly takes longer than 2 seconds. Give launch
  transactions an explicit target (\`config.transaction_sla.transactions["Launch"].threshold_ms: 8000\`);
  a transaction with its own target is judged on every sample, settled or not (except,
  on an iPad, a sample that was not timed, see [Timing on an iPad](#timing-on-an-ipad)), while every other
  transition keeps the built-in 2 seconds.
- **Nothing to judge on an iPad.** Every response-time goal (the run's P95 goal, a
  target of your own, a transaction rule on the duration) leaves out the samples whose
  screen was already there, or came at a time that is not known because the screen before the command could not be
  read or the freeze check may have hidden it. They still count as attempts, and a failed one still
  counts as an error. When no successful sample of a transaction was timed, the P95 goal
  shows **Not timed** for it, and a target or rule of your own shows \`not_evaluated\`
  with the reason "its screen was already there before the command or came at an
  unknown time". Neither is a pass or a fail, and either leaves the run's verdict
  **Inconclusive**. One target or rule that was not evaluated is enough for a CI run
  with **require SLA** to end \`MISSING_SLA\`; disable the target of a step whose screen
  is always there already.
  In the counts of a target, the samples that were not timed are the total less the
  eligible and the excluded ones. While a run is under way, its live P95, the P95 goal
  check and the P99 auto-stop leave such samples out too, on one machine and on load
  generators: a window in which steps finished but none was timed neither breaches a
  response-time limit nor ends a breach. A window in which no step finished does end one,
  so with a single slow device the live stop may not fire.
- **Short observer runs.** A one-device observer run gives each step few samples, so a
  single slow screen can drop a step below 95%. Set a lower required share for such runs
  (\`config.transaction_sla.default_required_met_pct\`, or \`required_met_pct\` on one
  transaction); that keeps the built-in target.

#### Device metrics

While the session runs, APEX samples the app and the device:
CPU (\`cpu_pct\`, the app's share of the whole device in percent: 100 means every core
is busy, not one core, so an app keeping one of four cores busy shows 25), memory
(\`mem_pss_mb\`, the app's proportional set size in MiB), battery level and temperature
(\`battery_pct\`, \`battery_temp_c\`), network bytes received and sent (\`net_rx_bytes\`,
\`net_tx_bytes\`, the change since the previous sample) and frames (\`janky_frames_pct\`
and \`frame_p90_ms\`, over the frames drawn since the previous sample; the first frame
values of a session cover the frames since it opened). Each sample also carries
\`interval_ms\`, the time since the session's previous sample, which is the span its
network and frame values cover: a source that did not answer in the previous sample
(it failed, was cut off or was resting) gives no network or frame value in the next
one, only a new starting point. Runtime settings ›
Protocol behavior & session › **Device metrics** turns it on or off
(\`config.appium.metrics.enabled\`); left unset it is on for every provider but
**Generic**. **Device metrics interval** (\`config.appium.metrics.interval_ms\`)
is how often a sample is due: every 5 seconds by default, from 1000 to 600000 ms (at
most once a second, at least once every 10 minutes). A
script that samples (metrics on, or left unset with any provider but Generic) needs
generators that advertise \`device_metrics_v1\`, so every virtual user of the run
samples alike; one with metrics turned off does not.

- **Only between steps.** An Appium session takes one command at a time, so a sample
  never runs inside a step: samples use the gaps (think time, pacing, the end of an
  iteration). A tick that falls inside a step makes a sample owed: the next step
  (or the next iteration's start) takes it before its own first command, so steps
  that run back to back still get a sample per tick, on average one per interval
  (each up to half an interval plus a step's length late, and never two within
  half an interval). At most one sample is owed at a time.
  A step that is ready while a sample is running waits for it, and a step that takes
  an owed sample waits for that too; either way its time starts with its own first
  command, so the wait is not counted, neither in the step nor in the transaction
  or iteration around it (the step's result shows it as \`step_wait_ms\`). The
  observer's journey slows by up to one sample round per interval; its measured
  times do not. Each step's result says how many samples the session has taken and
  how many ticks got none.
- **Where each value comes from.** When the session opens, APEX tries each metric's
  sources in order and keeps the first that works. Memory, battery and network come
  from Appium (\`mobile: getPerformanceData\`, \`mobile: batteryInfo\`). Appium's own CPU
  figure covers only apps that used CPU in the last few minutes, so CPU comes from
  \`top\` when it answers (with other providers, from Appium's figure: an average
  over \`dumpsys cpuinfo\`'s window of several minutes, not per interval, and 0 while
  the app runs but is idle); frames come from \`dumpsys
  gfxinfo\` and the battery temperature from \`dumpsys thermalservice\`. Those three run
  through \`mobile: shell\`, which APEX sends **only with the Local and Kobiton
  providers**; a local Appium must be started with
  \`--allow-insecure=uiautomator2:adb_shell\`. Memory, CPU and frames are the app's own
  (the app in \`appium:appPackage\`, else the script's **App ID**, else the app in front
  when the session opened);
  battery and network are the whole device's. Network bytes come from Android's
  recorded statistics, which it updates in steps, so a sample often shows 0 and a
  later one the traffic since.
- **What is missing, and why.** The session's device record (\`device_observer\`
  evidence on its first step) lists \`metric_sources\`: each metric's source and whether
  it is the app's or the device's, or why the device could not supply it (for example
  "this device provider is not asked for adb shell", or the start flag above).
  iOS reports almost nothing through Appium, so on iOS most metrics say so. A source
  that fails three samples in a row is not tried again. A sample's commands may take
  500 ms (not counting \`top\`'s own 250 ms measuring window, or the server round
  trip, which is measured whatever \`hub_correction\` says, and answers that found no
  app); when three samples in a row go over, the slowest source of the third (never
  memory) is dropped for the rest of the session, and several slow sources are shed
  one at a time; a sample under the budget starts the count over. If memory alone takes longer, nothing is
  dropped and the record notes it until memory is fast again; such samples have no
  500 ms limit (only the 5-second cut-off below). A sample is cut off
  after 5 seconds: the source still running is blamed only if it used at least half
  of that itself (it is then not asked again, memory after three such samples), and
  sampling pauses until the next step's command has been answered; that step
  carries the warning \`appium_device_sample_timed_out\`, because the device may still
  have been finishing the abandoned command. If the session-open check runs out of
  time, the sources it did not get to say "not probed" and are tried again after
  the next step; one that hung there (or failed once) is not asked again in that
  session, and if finding the app hung, the app's metrics say there is no app
  package. The app not running (stopped, or
  crashed and not yet back) is not a failure: its metrics are missing from those
  samples and return with the app. Appium takes about a second to say the app is
  not there (measured: memory and CPU each about 1.1 s), so such a source then sits
  out the next two samples. An app that never runs (a wrong or uninstalled package)
  therefore costs about 2.2 seconds of device time every third sample; steps that
  wait for it do not count the wait, and the record's note explains. The "three
  samples" counted for that note are samples in which the source was asked: with
  the pauses, about 35 seconds at the default interval. After three samples in a row without the app's
  process the record notes it (\`app_note\`): the app is not running, or check
  \`appium:appPackage\`, since a wrong package, or an app whose process has another
  name, looks the same; the note goes once the process has been seen twice. Each
  change re-attaches the record to the next step that runs (to the published
  attempt, if that step is retried).
- **Where the samples go.** Each step's result carries the samples taken in the gap
  before it (\`client_metrics.device\`), each with its values, their sources and the
  generator's time; a step that was retried carries the samples, record and
  warning of its earlier attempts too. Each result's \`skipped_ticks\`
  counts the ticks that got no sample: another tick fell inside a step before the
  owed sample was taken, or sampling was paused. Samples taken
  after the virtual user's last step are handed over when it ends, before its session
  closes. Each live interval sums the samples per device (by device label): each
  metric's average, maximum and latest value with its source, and the sample,
  skipped-tick and lost-sample counts. The live metrics and the saved history carry
  this as \`device\`, the archive's interval summaries keep it, and the archived run
  report sums it over the run (or the window you scope the report to) as
  \`device_metrics\`. In a distributed run each generator's samples count once, in the
  interval in which the controller receives them. If another controller takes over the
  run (high availability), samples the old controller received but had not yet
  published can be missing from the live metrics and history, or an interval it
  already published can be counted again; the archived run report is unaffected. At
  most 64 devices are kept apart; samples of further devices count under
  \`__other__\`. The dashboard does not chart
  them yet: read them from the run's metrics, history or report JSON.

#### Crashes and not-responding events

APEX watches the app under test for
crashes and "not responding" (ANR) events during every Appium session; nothing
needs to be turned on, but the script needs a generator that advertises
\`device_crash_v1\` and \`device_no_answer_v1\` (it marks steps the device server left
unanswered, which device SLAs read). A script for an iPad or iPhone on your own Appium
server also needs \`device_ios_v2\`.

- **How it finds them.** This item is about Android; an iPad works differently
  (see [App stopped or frozen on an iPad](#app-stopped-or-frozen-on-an-ipad) below). After every step, in the gap
  before the next one, APEX reads the device log lines written since the previous step (Android logcat)
  and looks for a fatal exception, a native crash or an ANR that names the
  app's process. The read takes a few milliseconds and is left out of the
  step's time and of the transactions around it. Crashes logged before the
  session opened are ignored, and so are other apps' crashes. The apps watched
  are the one the capabilities name (\`appium:appPackage\` / \`appium:bundleId\`),
  else the script's **App ID**, and up to three more the script activated or launched (as soon as the
  start command succeeded, so an app that crashes on its first launch is
  caught); a crash in any of them counts and names the app. The launcher and
  system apps never are watched. Only when the device log cannot be read does a failed step
  that needs the app (tap, type, wait, or a launch whose start command
  succeeded) ask whether the app is still running: two answers 300 ms apart
  saying it is not count as a crash. With a readable log that shows nothing,
  the step keeps its own error.
- **What you see.** The step during or after which the crash happened fails
  with \`app_crash:\` (or \`app_not_responding:\`), classed **App crash** or **App
  not responding** in the error breakdown. Its evidence (\`device_crash\`) holds
  the exception, the top stack frames and the log time, scrubbed like any
  other evidence. A crash between iterations fails the next step, marked
  "detected before the step began". A step whose own command succeeded, or whose crash
  was from before it began, is then not counted as a screen transition or an app launch. A crash of a
  watched app that is not the one in front (the capabilities' app after the
  script switched to another) is counted and shown on the step
  (\`device_background_crash\`, warning \`appium_background_app_crash\`), but
  the step does not fail and that app is not started again. On an iPad this needs your own
  Appium server (see [App stopped or frozen on an iPad](#app-stopped-or-frozen-on-an-ipad)). "In front" is
  the app the script last activated or launched, except that when a step
  fails, a watched app crashed during it, the app thought in front did not
  crash and is not in the foreground, and the step could not have opened
  an app itself (a launch, an activation or an execute step) (the script
  went back to the crashed app with a back tap, say),
  that crash is the step's result and the app is started again.
- **After a crash.** The next step starts the app that crashed again first,
  if it is still the app in front (not counted as a launch, not part of its
  time). A start that fails is tried again before a later step, three times in all. On an iPad that is also so when the app then runs only in the background, unless the script sent it there or opened another app with a launch or activate step.
  If a tap or a link brought another app to the front instead, APEX notices that only on your own
  Appium server with the XCUITest driver, and only for an app that the script used before.
  Otherwise it can bring the app that crashed to the front again, over the other one. Protocol
  behavior & session › **Relaunch
  after a crash** (\`config.appium.evidence.relaunch_after_crash\`) turns this
  off.
- **Counts.** Each device label counts its app crashes and not-responding
  events per interval, including the crashes of every watched app
  (companion apps and the fallback app included). The run totals are in
  the run report's Device experience section, and a device metric SLA can
  fail the run on them (**The crash gate**). Root-cause analysis can
  name **App crash on device** as a hypothesis when crashes happened in the
  failures' window.
- **Device logs.** Turn on Protocol behavior & session › **Keep the device
  log** (\`config.appium.evidence.device_log\`, off by default) to keep each
  device session's whole log, from every process, in the run archive (see
  [Device logs](#device-logs) below).

#### App stopped or frozen on an iPad

On an iPad or iPhone APEX asks the device
where the app is and, after a stop, reads the device's log to find the reason. It
asks after every step, before a step that waits for a still screen ends, about every
2 seconds while a step waits, and between iterations. Neither the check after a step
nor the reading of the log is part of the step's time.

- **What counts as stopped.** The app was in front, the script did not close it, and
  two answers at least 300 ms apart say it is not running (also checked before a step that
  opens, closes or hides the app, and before any step that follows a pause of 2 seconds or
  more). The step ends at once
  instead of waiting out its time, fails with \`app_crash:\` and counts as an app
  crash, also when its own tap had passed. The text says that the app *stopped*, and
  when it was last seen in front. The next step starts the app again, as on Android.
- **Why it stopped.** The text starts with the reason iOS logged, such as "iOS says it
  crashed: SIGSEGV". If the log has none, or a reason APEX does not know yet, or nothing
  from that time, the text says that. An app somebody else closed also counts, and the
  text says it was closed from outside the script. APEX does not keep the log. Appium's own log file on the Mac
  can contain a short piece of it, and with a remote Appium server the log also crosses
  the network to the load generator. A proxy in front of that server must pass on
  Appium's \`Date\` header, or have the same clock as the Mac. With
  \`appium:skipLogCapture\` on, the log cannot be read. On a device cloud APEX does not
  read it, and the text says that iOS does not say why. The crash reports on the iPad
  may tell more. The reasons were checked on a simulated iPad, not on a real one yet.
- **What does not count.** An app that the script closed. An app that never ran in the
  session, such as one that is not installed. An app that ended while it was in the
  background counts only if iOS logged a
  crash, such as SIGSEGV or SIGABRT: the step then fails with "crashed while it was in the
  background", and APEX does not start the app again. An end to free memory, or one whose
  reason APEX cannot read (also on a device cloud), does not count: the step's detail then
  says "The app ended in the background". APEX says so only when it saw that the app had
  left the front, or when the script sent it away.
- **An app last seen in front.** It counts as stopped in front, also when iOS ended it to
  free memory, and the next step starts it again. That is also so when another app is in
  front by the time APEX asks: APEX cannot tell whether that app came first, or appeared only
  because this one stopped. So if a script uses two apps, and the other app ends in the very
  step that comes back to the tested app, that counts as a crash of the other app, and the next
  step opens it again. If you want the tested app then, open it with a step.
  After a step that does not wait for its screen (typing, gestures, a tap with \`params.settle: none\`) APEX may not have seen the app
  leave. If iOS then ended it to free memory or with SIGKILL, the text adds "it was not seen
  to leave the front, but may have".
- **An app the script left for another one.** On your own Appium server with the XCUITest
  driver, APEX also asks after each step about the apps the script used before, up to three.
  If iOS logged a crash of one, it counts and is shown on the step, but the step does not
  fail and APEX does not start that app again. An app that iOS ended to free memory does not
  count. If that app comes back to the front without a step that opens it, for example after
  a tap in the other app, APEX treats it as the app in front from then on. It does so only
  once the app it expected in front answers that it is not there, and not while that app
  stopped in front and is still to be started again. On a device cloud,
  APEX asks only about the app the script opened last.
- **An app that iOS started again.** An app can crash while a warm launch or
  \`mobile: backgroundApp\` with a time has it in the background, and the same step then starts
  it again before APEX asks. On your own Appium server with the XCUITest driver, APEX
  compares the app's process right before and right after such a step. If it is a new process, a warm
  launch is counted as a cold one, with the warning \`appium_launch_mode_mismatch\`. If the iPad
  does not name the process right before the step, APEX compares with the last one it knows, and
  the launch counts as cold only if iOS logged that the app ended after APEX last saw it running. If the log does not show it or cannot be read, the launch
  stays warm, without a warning. If iOS
  logged a crash, the step fails with \`app_crash:\`, also when the launch itself failed because
  its screen did not come. A warm launch that opens the app from behind another app is
  compared with the process that APEX read last, which can be from an earlier step or from the
  opening of the session.
- **An app that iOS started again between two steps.** In Single App Mode, for example,
  iPadOS can start a crashed app again before APEX asks. APEX notices this only at the next
  warm launch of the app, also one from behind another app, or \`mobile: backgroundApp\` with a
  time, when the process is another one than before. If iOS logged a crash, it counts, and that
  step fails with \`app_crash:\` and "detected before the step began". The step is then not counted
  as an app launch. If iOS logged another end, for example to free memory, nothing is counted and
  the launch stays a warm one.
- **Crashes that APEX can miss.** The process cannot be compared on a device cloud, when the
  iPad does not name the app's process after the step, or when it does not name it before the step
  and APEX knows no earlier one. Such a crash is then not counted, nor is one after which iPadOS started the app again between two steps if no such step follows, or if a step other than a launch, or APEX after a crash, opened the app last and no such step came between that and the crash. A cold launch can also be
  counted as a warm one. A crash in the background is also missed when the device's log no
  longer holds it or cannot be read. When a step returns from another app to the tested app,
  and the tested app crashes before APEX has seen it in front, a crash that iOS logged is
  counted as one in the background and the app is not started again; an end that iOS did not
  log is not counted.
- **The app left the front.** When another app or the Home screen is in front after a
  step, such as a browser that a link opened, the step's detail says "The app left
  the front". The step does not fail for that.
- **Noticing a freeze (off by default).** On your own Appium server with XCUITest driver
  12.22.4 or later, add the capability \`appium:settings[accessibilityDeadline]\` with the
  value \`5\`. In the script editor, tick **Detect a frozen app** (an iPad script's Runtime
  settings › Protocol behavior & session, under **Advanced**): it writes this capability,
  and unticking it removes it. A step then fails with \`app_not_responding:\` when the app does not become
  idle for about 5 seconds while the step looks at the screen. The app is frozen, or so
  busy that it never pauses. A slow backend alone normally does not cause this, but an app
  that waits for its backend on the main thread does freeze. Use 5: a value below 5 or above
  600 leaves the check off. On a device cloud APEX does not check, and leaves the
  capability out of the session.
- **When the check starts.** APEX keeps the check off while an app opens, also from the
  Home screen. It starts with the first tap or typing after that which is timed to its next
  screen, and stays on until the app is opened again. Turning it on is not part of any step.
  All steps before that tap run without the check, such as each **appium_wait**, because
  turning it on would make a wait look shorter than it was. A script that opens the app in
  every iteration needs such a tap after each opening. A script without one is never
  checked.
- **It changes your numbers.** Without the check, a step with a 6-second freeze passes with
  a long time. With it, the step fails and has no UI time, so percentiles can look better
  while the app got worse. Always read the failed steps beside the times, and compare only
  runs that both had the check on or both off. A step also gets no UI time when the check
  may have hidden the screen for a moment, because it failed or a look at the screen was
  slow; it then passes as not timed. On a simulator, steps took about 15 to 25 ms longer
  with the check on.
- **After a freeze.** One freeze counts once as not responding, however many steps fail on
  it; the error breakdown counts each of those steps.
  The next step waits up to 20 seconds until the app answers again. APEX
  does not close a frozen app by itself. If the app stays frozen, only an
  **appium_launch_app** step in \`cold\` mode helps: opening the app again without closing it
  does not wake it. The step ends the frozen app directly and then opens it. Ending it takes
  less than a second on a simulator. On a real iPad this has not been tried yet.
  Closing the app is not part of the launch time and does not count as a crash. An
  **appium_terminate_app** step, or **appium_execute** with \`mobile: terminateApp\`, closes a
  frozen app in the same way, also when the script opened another app or the Home screen
  since. Pressing Home on a frozen app takes 30 to 60 seconds and fails the rest of that
  iteration. Opening another app over a frozen one takes about a minute. APEX does not
  collect the iPad's crash reports.
- **If a frozen app cannot be closed.** The step fails after about two minutes with "the frozen
  app could not be closed". APEX does not open the app then, because that would block the
  Appium session for minutes. The session goes on, and the next cold launch tries again. It
  can fail with the same text, for up to 5 minutes, until the app has ended.
- **Teardown steps and a frozen app.** They do not wait for the app to answer, and do not
  turn the check on. All of them together have 30 seconds, so a step that cannot end the
  frozen app directly fails at once, unless the app has ended already.
- **Which freezes are not noticed.** A freeze between two steps, while the app is
  opening, in the steps before the check starts, or in a web page inside the app. A freeze
  shorter than about 5 seconds, counted from the look at the screen. A sign-in sheet or
  a system dialog that hangs is not counted as your app. APEX cannot say how long a
  freeze lasted.
- **When freezes are not measured.** The count reads "not measured on iOS", never 0, in
  the run report, in a baseline comparison and in SLAs, and an SLA on
  \`app_not_responding\` never passes for that device. While a run with the check on has had
  no look at the screen answered yet, the SLA reads "not measured yet". Where the session
  recorded why, the
  reason follows in brackets. This is so without the check, with
  a value above 5, with the screenshot probe, on device clouds, with an older driver, when
  the Appium
  server's settings could not be read,
  and when any session of the run on that device could not check. It is also so when
  APEX could not tell for a moment: the app did not answer a look at its screen, or
  refused one in a way that shows no freeze of your app; or a freeze can hide behind
  something that took about 5 seconds, such as a tap while Appium waited for the app to
  be still, or a look in a step before the check started. If you bring your own WebDriverAgent,
  do not use the check with versions 16.8.0 to 16.14.0: it can crash web pages. Without
  the check, a step on a frozen app fails when its wait runs out, as on a slow backend;
  the failure screenshot and the step's video may help you tell them apart.
- **The helper app stopped.** Appium drives the device through WebDriverAgent, a
  helper app that it installs there. When two answers at least one second apart say it
  cannot be reached, the step fails with "WebDriverAgent stopped answering", classed
  **session_lost**, and APEX opens a new session before the next iteration. It is not
  counted as an app crash. A single failed answer, or none within 5 seconds, changes
  nothing.
- **Name the app.** Set \`appium:bundleId\` or the script's **App ID**
  (\`config.appium.app.id\`), so that APEX knows which app to watch. An
  \`appium:appPackage\` left from an Android script is ignored. A script with an
  **appium_launch_app** step that names no app is refused.
- **From when crashes count.** APEX gives a crash count only once it has seen the app
  in front in the session, normally as the session opens; the count then stays when the
  app leaves the front. If it never does, for example because the bundle ID is wrong or
  names another app that is only open in the background, the run report shows no count
  and says why, and a crash SLA does not pass for that device.

These checks were built from tests on the iPad simulator. They have not been run on a
real iPad yet.

#### Device video and screenshots

Turn on Protocol behavior & session ›
**Record the device screen** (\`config.appium.evidence.video\`; in an iPad script the switch
is in **iPad setup** under Target & identity) to keep a video of each device session in the
run archive.

- **How it is recorded.** Appium records the screen in segments of
  **Video segment length** seconds (\`video_segment_seconds\`, 120 by default,
  60 on an iPad of your own Appium server, 10 to 170). A segment is cut between steps, also during a long think time
  when no step is running, and the cut is never part of a step's time. Each
  segment lists the steps it shows and when each one starts in the video
  (to within the small error the session list gives), and failed steps are
  marked. A step the run retries is listed once, at its last attempt. When
  video is on, a failed step also keeps a screenshot (its last attempt's
  only). Every **appium_screenshot** step keeps its image whether video is
  on or not. Finished segments and screenshots go to the run archive as
  they are cut, not at the end of the virtual user. Script replays and
  shakeouts record nothing: they have no run archive to keep it in. If the
  device refuses to start recording three times in a row, the session
  stops trying and its record says the video is unavailable. Handing the
  evidence over never counts toward a step's or transaction's time. When a
  virtual user leaves normally (its iterations are done, the duration
  ends, the load is ramped or scaled down, or the run is stopped
  gracefully), its last video segment is kept and all its device sessions
  are closed. Only stopping a run hard (or aborting it) leaves out a video
  still being copied off the device (counted as stopped with the run); the
  device session is still closed, but sessions lost earlier in the run are
  not retried.
- **An iPad on your own Appium server.** Apple's own screen recorder records it, at 10
  frames a second. The Mac does not need ffmpeg. A real iPad needs iPadOS 18 or newer, a
  current XCUITest driver and a root tunnel on its Mac: see [Video of a held iPad](#video-of-a-held-ipad) under
  [Held iPads](#held-ipads).
  Without them the steps run as usual, and the session says why it has no video. At the
  end of a run APEX stops the recording and fetches the last clip, which usually takes a few
  seconds. If the iPad does not answer, a run on the controller can take about 50
  seconds longer. The recording ends before the first teardown step, so clean-up steps
  are never in the video of an iPad. If the iPad does not hand over its last clip, Appium
  can stay busy with it for up to 2 minutes, and the teardown steps can then fail. Check
  the state of the app before the next run. For runs on the controller,
  \`APEXLOAD_TEARDOWN_TIMEOUT=60s\` in the controller's environment can help: it gives the
  last clip and the teardown steps 60 seconds each instead of 30.
  A load generator stops a run hard when it has not
  ended 5 seconds after its duration is over or after you pressed **Stop**. A hard stop
  leaves the recorder 3 seconds in all, counted from that moment, and then APEX closes
  the session. A last clip that does not arrive in time is lost, and the session says
  that the iPad needs a clean-up. If you abort a run while its iPad hangs, wait some
  seconds before the next run on that iPad: Appium may still be closing the old session.
  A step's place in the video can be off by half the time that the start of the recording
  took, plus one frame. That was about 0.2 seconds on a simulator. The first start on a
  real iPad can take longer. The session list gives the value for each segment. A step is
  never cut, and the iPad's recorder has no limit of its own. So a step longer than about
  3 minutes with a screen that moves all the time can lose its whole clip as too large.
- **Everything on the screen is recorded.** That includes notifications and what you type
  by hand, for example when you sign in. APEX cannot recognize a secret that it did not
  type itself. Use synthetic data and a test account.
- **Where to find it.** The run report's **Device** area shows it (see
  the run report areas below). Through the API, \`GET
  /api/v1/tests/{id}/archive/device/sessions\` lists each session's
  segments, step positions and screenshots, and says why anything is
  missing; anyone who can see the run can call it. \`GET
  /api/v1/tests/{id}/archive/device/artifacts/{artifact}\` downloads one
  video or screenshot and needs editor access to the project; videos
  support range requests, so a player can seek. \`GET
  /api/v1/tests/{id}/archive/device/sessions/{session}/steps\` lists one
  device observer's steps (start time, UI time, command time, hub round
  trip, resolution, outcome, screenshot, crash excerpt, launch, and the
  video step it maps to, and how long after the step's start its command
  was sent); \`{session}\` is the \`session_key\` the report's
  \`device_sessions\` or \`device_sessions_unopened\` list gives. Anyone who
  can see the run can call it; like other archive drill-downs, two calls
  per user at once (more are refused with 429 and can be retried; the
  Device area retries once after the time the server asks for).
  When run archives are kept
  in object storage, opening a run's report does not download its videos:
  each one is downloaded and checked the first time someone opens it.
  Because of that, checking such an archive's integrity reports
  **partially verified**: videos and screenshots nobody has opened yet
  are listed as not checked until they are downloaded, and a CI run's
  evidence counts them the same way. A downloaded copy that no longer
  matches the archive is removed, counted as not checked, and downloaded
  again the next time it is opened. Safe exports of the archive never
  include the files or the session list.
- **Limits.** 64 MiB per segment, 256 MiB of video per session, 1 GiB of
  device evidence per run, 8 MiB per screenshot, and 200 screenshots or 128 MiB of them per
  session, whichever
  comes first. A generator also holds at most 1 GiB of evidence waiting for the
  archive. Anything past a limit is left out and counted with the reason. On an iPad 256 MiB
  is only about 11 minutes of a screen that keeps moving, and the
  device's lane says when its video ended at a limit, and why. A device cloud whose options
  the script names (\`sauce:options\` and the like) records with its own recorder, not with
  the Mac's.
  Once the run as a whole is full, a virtual user stops recording rather
  than recording video that cannot be kept. When the run archive has no
  room left for a virtual user's video segment, that virtual user records
  no more video but still keeps the screenshots that fit. An archive lists
  at most 1,024 device sessions; a virtual user whose session cannot be
  listed stops recording video and screenshots.
  In a distributed run the session list is collected before the videos, so
  a run near its limit still lists every session. When the generators
  together have more than 1,024 sessions, they are listed in generator
  order, so collecting the archive again lists the same ones.
- **How long they are kept.** Videos and screenshots can be downloaded for
  **Device evidence retention days** (Settings › Archive & HAR retention, 7
  by default) after the run, for videos, screenshots and device logs. The player and the
  step's screenshot show the date. After that the download
  answers that the evidence has expired, and APEX deletes the files from the run archive, on
  disk or in object storage (it checks every hour, a limited number of runs at a time, and
  not in the first hour after an upgraded controller first starts). This happens even when archive
  retention is switched off. An administrator can keep the files instead, for all runs
  (\`-1\`) or, with a compliance policy, for some. The
  rest of the run stays, a saved comparison still works, and the archive's integrity check
  says how many files were deleted
  and when. A shorter setting deletes older files at the next check, and they cannot be
  brought back. **Upgrading to a version that deletes them also deletes the older files of
  runs you already have**: before you upgrade, download what you want to keep, or ask your
  administrator to raise the setting or
  [switch the deletion off](ENTERPRISE_PLATFORM_RUNBOOK.md#upgrading-an-existing-install-to-this-release). Bucket object versions, backups and downloaded copies are not touched. APEX writes
  the local files so that only the controller's own account can read them (on a load
  generator, the generator's account). On Windows these file modes set no access list: the
  files keep the folder's permissions, so restrict the archive folder. Files written by an
  earlier version, and object storage, keep their own access rules.
- **Secrets on the device.** Screens can show what a step typed. From the
  first step that types or sends a secret-store value to a device, also
  encoded (URL-escaped in a deep link, base64 in a clipboard), no more
  screenshots or video are kept for that virtual user, on any of its
  devices: a parallel branch's device counts too. The report's device notes and the device's
  lane on the **Device** tab say why. A secret used only in the Appium server URL, as a
  device cloud credential, to choose the
  device (\`appium:udid\`, \`appium:deviceName\`, \`appium:platformVersion\`) or in an entry of the
  script's device list does not count. APEX keeps this per virtual user and per run, but a
  held iPad keeps its last screen. A later run can record or picture it as its session
  opens, so end each script on a screen that shows no secret. To keep them anyway, the
  script's author can turn on
  **Keep screenshots and video after a secret is sent to the device**
  (\`keep_pixels_after_sensitive_input\`) in the script's Appium settings; it
  cannot be set by an import or a runtime override (a run or scenario that
  tries lists it under \`ignored_runtime_fields\`). The session records the
  option; once a secret does reach the device under it, the session and the
  run archive record that the option was used.
- **Device clouds.** With the BrowserStack or Kobiton provider the cloud
  records the session itself, and the run downloads that recording when the
  virtual user ends, waiting up to two minutes for all its sessions together.
  A recording that is not ready by then, or is larger than one video segment
  may be, is listed as omitted. The virtual user counts as finished
  meanwhile. The run shows as running until its last recording is settled, up
  to two minutes after its load ended; its end time, duration and rates stop
  where the load did. **Stop** cuts that wait to a few seconds, and recordings
  not ready by then are omitted; a run whose load had already ended still
  completes, unless its controller fails over before that stop is finished:
  the run then ends aborted. The cloud keeps its own copy even when the run withholds the video because a
  secret reached the device. Neither provider has been run on a live account
  yet.

- **Limits.** An iPad's or iPhone's log does not show APEX that the app stopped;
  only the check of the app's state does ([App stopped or frozen on an iPad](#app-stopped-or-frozen-on-an-ipad)). If an
  Android device cloud blocks the log command, the session record says the log is
  unavailable and only the app-state check applies. A crash that takes the
  Appium session down with it is reported as a lost session, not counted as a
  crash. A session with no known app to watch watches nothing: this is common
  on iOS device clouds whose capabilities only upload an app file
  (\`appium:app\`) when the script never launches or activates an app. Such a
  session claims no crash watch (the session record says why, in
  \`crash_watch_reason\`), so its device's zero crashes is not a measured zero. The same
  holds on an iPad until APEX has seen the app in front.

#### Device logs

With **Keep the device log**
(\`config.appium.evidence.device_log\`) on, each device session keeps its
whole device log in the run archive. The generator needs feature
\`device_log_v1\`.

- **How it is read.** The log is read where crash detection already reads
  it, between steps (after each step, as an iteration starts and as the
  virtual user ends), so keeping it adds no command to a step and no time
  to it. Lines the device logged just before the session was asked for
  (the app starting) are kept, only when the device clock offset was
  measured; older ones are not. Only Android's logcat is kept for now: an
  iOS session keeps no log, and its device evidence counts the log as not
  kept (\`log_unreadable\`, with the session record's reason).
- **Clock.** As each session opens, the device's time is read once,
  bracketed by the command's send and answer, to measure how far the
  device clock is from the load generator's (the offset, its error bound
  and the read used are kept with the log). On a local Appium server that
  allows \`adb_shell\`, and on Kobiton, the time is read to the nanosecond with \`date\`
  (\`shell_date\`), so the error is about half the round trip; otherwise
  Appium's device time is used (\`device_time\`, whole seconds, so the error
  is up to a second). With it, every line is placed on the run's timeline.
  If the device time cannot be read, the log is still kept and says why;
  each line then shows its own device time, marked as the device's, and is
  not linked to the timeline.
- **Several logs.** A session that is renewed during the run starts a new
  log, so a virtual user can have several, in the order they started. The
  log of a replaced session is handed to the archive at the renewal.
- **Limits.** 16 MiB per log: past it the log keeps its start and its end,
  and a marker line says how many lines were left out where. Marker lines
  also show a stretch the log could not be read (also after one failed
  read, whose lines the server may have dropped), a session lost under the
  log (its last lines are read once more), and a read that found the
  server's log buffer full (lines may be missing before it). Logs count
  toward the device evidence limits (1 GiB and 4,096 files per run); a log
  read but empty is not kept. A log that was never read, or could not be
  handed to the archive, is counted as not kept with its reason.
- **Privacy.** Every line is scrubbed with the run's redaction rules before
  it leaves the virtual user, and nothing is kept while runtime credentials
  cannot be redacted. A device log can still hold personal data, so
  reading it needs editor access to the project; it stops being served
  after **Device evidence retention days** (APEX then deletes the file, see **How long
  they are kept** above), and safe exports never include it.
- **Where to find it.** In the run report's **Device** area (below). \`GET
  /api/v1/tests/{id}/archive/device/sessions/{session}/log\` (editor access)
  returns a page of one virtual user's log: \`log\` picks among its logs
  (from 1, or by its file name), \`from_ms\` and \`to_ms\` a window in
  milliseconds from the run's start, or \`from_at\` and \`to_at\` one as Unix
  milliseconds (on the generator clock; not applied to a log without a
  clock offset, which the answer says; a window that starts where lines
  were left out begins with the marker line), \`level\` a lowest level
  (\`verbose\`, \`debug\`, \`info\`, \`warn\`, \`error\`, \`fatal\`), \`q\` text to find
  (at most 256 bytes, any case), \`app_only=true\` the watched app's
  processes only, \`include_line\` a line every filter lets through,
  \`cursor\` and \`limit\` (500 by default, at most 2,000) the page. Each row
  has the line's number, text, device time, time on the generator clock
  and from the run's start (when the log has a clock offset; a line whose
  time is far outside the session, such as after a clock reset, is not
  placed), its own device-local time when it is not placed, level, process
  id, tag, and whether it is the app's, a crash line or a marker.
  The answer also lists the log's crash and not-responding lines. Like
  other archive drill-downs, two calls per user at once; more are refused
  with 429 and can be retried. The whole file downloads from the device
  artifact route.

#### App launch timing

One **appium_launch_app** step measures a cold or a warm launch
of the app. Set **Launch type** (\`params.mode\`) to \`cold\` (the step closes the app first, skipping that
when it is not running, and confirms it stopped) or \`warm\` (it sends the app to the
background first and confirms it left the front), and name in **Next screen's element**
(here the step's \`target\`, with \`params.using\` for its locator, accessibility id by default) an element that proves the
app is usable, such as its main list or toolbar. The app is \`params.bundle_id\`, or the
session's \`appium:appPackage\` (Android) or \`appium:bundleId\` (iOS), also inside
\`appium:options\`, or the script's **App ID** (\`config.appium.app.id\`). On an iPad or iPhone
one of these must name the app: an app file or cloud upload (\`appium:app\`) alone does not,
and validation refuses the script. On Android, a script whose capabilities only install an
app file or cloud upload passes validation and launches the app the session opened with
(the app in front as the session opened, never the launcher or a system dialog; looked for
again as each later session opens until found, then kept for that virtual user); name
\`params.bundle_id\` if the step says it cannot tell which app to launch. Validation asks
for \`params.bundle_id\` when such a session sets \`appium:autoLaunch\` false. On Android with
UiAutomator2 the step starts the app's activity (\`params.activity\`, which must belong to
the launched app, else the session's \`appium:appActivity\` when the app is the session's)
and reads Android's own launch report; with no usable activity (none known, an
\`appium:appActivity\` such as an inner class the step may not start, or another driver)
it activates the app, and the evidence's \`activity_note\` says why. Android's own errors
(an activity that does not exist, or an \`Error:\` line in Android's answer) fail the step
at once.

The step's time, \`launch_ms\`, is the time until the next screen's element is usable: from the
start command to the first look that finds it, less the Appium server's round trip.
Preparing the app is left out, also when the launch fails after its start command. It
is the step's duration, so it reaches transaction rows, SLAs and baselines like any
step's time.

- **The OS's figure.** When Android reports a launch time (\`TotalTime\`, to the app's
  first frame) the step keeps it as \`os_launch_ms\` beside \`launch_ms\`
  (\`protocol_evidence.device_launch\`, with \`os_state\` cold, warm or hot and \`os_wait_ms\`).
  A hot launch (Android brought the app's task back without starting an activity)
  usually reports none, an app started with \`mobile: activateApp\` and every iOS launch
  report none: \`os_launch_ms\` is then absent, never 0. \`launch_ms\` is always later than
  the OS's figure: the first frame is not yet a usable app. On the lab's Android 16
  emulator (not a real device), cold launches of Contacts measured \`launch_ms\` 604-848 ms
  against an OS figure of 327-463 ms: the search bar showed a median 395 ms after the
  first frame in one run and 450 ms in another, most of it the app's UI thread still busy
  after that frame. That misses the 150 ms target for \`launch_ms\` against the OS's figure.
  In an earlier run an app idle after its first frame (the camera) came within
  89-200 ms. Warm launches of Contacts on the same emulator took 186-363 ms.
- **Preparation that fails.** If the app is still in front after it was closed (cold)
  or sent to the background (warm), the step fails with
  \`appium_launch_precondition_unmet\`, naming the app state it saw (or saying the app is
  not installed), and measures nothing.
  An app the OS starts again in the background right after it was closed (an alarm
  clock) is launched anyway and counted warm, with the mismatch warning below.
- **Mode check.** A launch the OS reports as the other mode (a cold launch of an app the
  OS restarts by itself comes out warm; a warm launch of an app the OS killed in the
  background, or of an app that was not running, comes out cold) still succeeds, with
  the warning \`appium_launch_mode_mismatch\`, and is counted under the mode that
  happened. Android's hot launch counts as warm. Without an OS report, the app's state
  just before the start decides (not running: cold). On an iPad with your own Appium server,
  a new process after a warm launch also makes it a cold one. Apps the OS keeps alive (alarms,
  services) cannot be cold-launched reliably; Android Settings reports itself not running
  even in front and is unsuitable for launch timing.
- **An iPad that does not say where the app is.** Before a warm launch APEX sends an app
  whose state is unknown to the background too. If the state stays unknown, the app may
  still have been in front: the step succeeds with the warning
  \`appium_launch_state_unknown\` and counts no launch time. As in the next item, its row
  still carries the \`device_launch\` tag and the step's duration.
- **Android gave up its own wait.** When Android's launch report times out
  (\`Status: timeout\`), the step still succeeds if the next screen's element appears, with the
  warning \`appium_launch_os_status\`, but its time includes Android's whole wait, so it
  is not counted as a launch time (\`launch_cold_ms\`, \`launch_warm_ms\`). Its row still
  carries its \`device_launch\` tag and that duration into transaction rows, percentiles
  and SLAs: exclude rows that carry \`appium_launch_os_status\` from launch figures. The wait for the next screen's element (\`params.timeout_ms\`) runs
  from the start command; if the start command answers after it has run out, the step
  still looks once before it fails.
- **An iPad app zooms open.** A warm launch's time ends when the next screen's element can be
  found, which on an iPad is before the opening animation is over. Taps sent during that
  animation can land on the wrong button, so after a command that opens an app or brings
  it back to the front, APEX waits 1 second from the command's answer before it goes on.
  Outside a \`parallel\` block, that wait is in no step's or transaction's time.
- **First launch after install.** The first cold launch after an install includes the
  app's first-run work: run a warm-up iteration first, or leave the first iteration out
  of the comparison.
- **A next screen's element that never shows** fails the step as a timeout; its evidence and
  error keep the launch state the OS reported.
- **Where the times go.** Each launch is tagged \`device_launch: cold\` or \`warm\` (a
  transaction holding a launch and another settled step: \`multiple\`); a retried launch
  is counted once, under the mode of its last attempt. A launch is not a screen
  transition, so the built-in 2-second target never judges it; give it a target of its
  own. Because a launch is counted under the mode that happened, the step's transaction
  rows, and an SLA on its name, can mix cold and warm samples: filter them by
  \`device_launch\`, or read the device metrics \`launch_cold_ms\` and \`launch_warm_ms\`,
  kept per device with the other device metrics (count, average, maximum and latest).
  Percentiles come from the step's transaction rows. A script with a launch step needs
  generators that advertise \`device_launch_v1\`. The editor's **Insert action** dialog
  starts an app launch step as a cold launch.

#### Why a device step failed

When a step fails, its error class says why:

- **timeout**: the element did not appear, show the expected text, or become ready in
  time, or a command ran out of time;
- **connection**: the Appium server could not be reached;
- **session_lost**: the device's session ended (the server or the cloud closed it, or
  the automation server on the device crashed; on an iPad that is WebDriverAgent). The iteration stops there. Before the
  next one, APEX Load opens a new session and runs the script's init steps again, so the
  app is back where the iteration starts. If the new session cannot be opened, that is
  recorded as a session_lost error on a "session renewal" row and the iteration is
  skipped; APEX Load tries again before later iterations, waiting 5 seconds after the
  first failure and doubling up to 2 minutes. If the init steps fail after a new session
  opens (the app may still be starting), their failures are recorded, the iteration is
  skipped, and they run again 5 seconds later, before the next one. A debug replay
  instead stops at a session it cannot reopen. A session lost during the very first
  init ends that virtual user, as any failed init does. A transaction the lost session
  left open (its end marker never ran) is recorded as failed;
- **assertion**: the server's message reads like a failed check (it mentions an
  expected value or a validation);
- **other**: anything else the server refused.

Appium steps carry no HTTP status, so a step retry limited to \`5xx\` responses never
retries them; use \`timeout\` or \`network\` (a server that could not be reached) instead.
A skipped iteration still counts toward an iteration limit and uses its data row.

A redirect from the Appium server is followed only to a host the project's runtime
target policy allows.

#### Held iPads

A held iPad is a real iPad on your desk, connected by USB to a Mac that runs Appium.
APEX's iPad support has been checked on a simulated iPad only, never on a real one.
The steps below that need a real iPad come from the Appium driver's code and from
Apple's rules, so expect to adjust them, and check the first results with care.

##### Where does APEX Load run?

Answer this first. Appium on your Mac listens on that Mac only (step 7 below), so the
controller or load generator that opens the iPad's session must run on the same Mac.

- **APEX Load on the Mac itself**: the
  [Desktop workspace](ACCESS_SURFACES.md#2-desktop-local-workspace), or a controller you
  run there. The steps below are written for this case, also the replay of the first session.
- **A shared, hosted dashboard**: its controller cannot reach Appium on your Mac. There are
  two ways, and we have not tried either with a real iPad.
  - Ask your platform team for a load generator on this Mac, connected to the shared
    controller. APEX Load releases no macOS generator, so they build it from source. In the
    scenario, set the iPad group's placement to **Pin to host(s)** with that generator. One
    iPad named in the script works this way, without a device list: its session opens beside
    the load. Build the generator from the same version as the controller.
    The editor's replay runs on the controller, so do the first session as a run of a
    scenario that holds only the iPad's group.
  - Or run the iPad's script from the Desktop workspace on the Mac while the HTTP load runs
    from the shared controller. These are two runs: no report holds both, and you start
    them so that the iPad measures while the load is steady.

##### The Mac, once

1. Install an Xcode version that supports the iPad's iPadOS version. Open it once and let
   it install its iOS platform.
2. In Xcode › Settings › Accounts, sign in with your Apple Developer account. Note the
   team ID: for a paid team it is under **Membership details** in your account on
   developer.apple.com. A paid team is strongly preferred: with a free one the signing
   ends after 7 days.
3. Install Node.js: version 20.19 or a later 20, 22.12 or a later 22, or 24 or newer, with
   npm 10 or newer. \`node --version\` and \`npm --version\` show what you have.
4. Install Appium 3 with \`npm install -g appium@3\`, then its driver for iPads with
   \`appium driver install xcuitest\`.
5. Check the Mac with \`appium driver doctor xcuitest\`. The required checks must pass. The
   optional ones are not needed for these steps.
6. Turn sleep off and keep the Mac on power.
7. Start Appium with \`appium --address 127.0.0.1\` and leave its window open. By default it
   listens on every network address, so anyone nearby could use it.
8. Run APEX Load on this Mac, or a load generator on it: see
   [Where does APEX Load run?](#where-does-apex-load-run). The first session below is a
   replay, which the controller runs.
9. Use a private Wi-Fi for the iPad and the Mac. WebDriverAgent, the helper app that
   Appium installs on the iPad, listens on the iPad's network addresses without a
   sign-in, and APEX does not close it off.

##### Each iPad, once

If the iPad is managed (MDM), its management can forbid Developer Mode; ask first.

1. Connect it by USB, unlock it, tap **Trust** and enter the passcode.
2. Turn on Settings › Privacy & Security › **Developer Mode**. Restart and confirm. If it
   is not in the list, do step 3 first: it may appear only after Xcode has seen the iPad.
3. In Xcode, open Window › **Devices and Simulators** and wait until the iPad is prepared.
   Note its udid: the window shows it as **Identifier**. With the iPad connected,
   \`appium driver run xcuitest list-real-devices\` shows it too.
4. Turn on Settings › Developer › **Enable UI Automation**.
5. Set Auto-Lock to **Never**. Keep the iPad on power and unlocked, turn notifications
   and automatic updates off, and keep the app in full screen and in one orientation.
6. Leave Reduce Motion as your users have it. Changing it changes what is measured.
7. Install your app, open it by hand, sign in, and answer all its permission questions.
   APEX does not need the password. Do not turn on automatic accepting of alerts: it can
   press "Don't Allow".
8. Find the app's bundle ID. Ask its developers, or run
   \`xcrun devicectl device info apps --include-all-apps --device\` followed by the udid: it
   lists the installed apps with their bundle IDs.

##### The first session

1. Save the udid as a project secret, for example \`IPAD_UDID\`, under
   [Shared assets → Secrets](#/shared-assets?section=secrets).
2. Create a script with the **Mobile device (Appium)** protocol. In Runtime settings ›
   Target & identity, fill in **iPad setup**: Appium server URL \`http://127.0.0.1:4723\`, iPad
   UDID \`{{secret.IPAD_UDID}}\`, App bundle ID, **Keep the app signed in** and, under
   **Signing (real iPad)**, Apple team ID, WebDriverAgent bundle ID, WebDriverAgent build
   folder and **Let Xcode register this iPad**. Open **Advanced** under Transport &
   connections and set **Session start timeout** to \`600000\`. Add the two steps of the example
   below (an app launch and a tap with **Next screen's element**) and save. A new Appium
   script records each step's time on its own already. The **Session start timeout** also
   gives the build of WebDriverAgent its time: APEX sets \`appium:wdaLaunchTimeout\` from it.
   \`appium:showXcodeLog\` has no field: add it under **Capabilities (JSON)** if you want it.
   Or use the JSON instead: open the script's **DSL** tab, choose **Edit in Full Script
   JSON**, paste the example below and replace its placeholders, then choose **Apply
   changes** and save.
3. Keep the iPad unlocked and choose **Debug > Run a single iteration** (with a generator on
   the Mac and a hosted controller, run the one-group scenario instead). Appium now builds
   WebDriverAgent, signs it and installs it on the iPad, which takes minutes. The example
   lets the session take 10 minutes to start, the longest that is allowed.
4. If the iPad asks, trust the developer under Settings › General › VPN & Device
   Management. Then start the replay again.
5. When the replay passes, change the script for later runs (see
   [After the first session](#after-the-first-session)), and give it a group of its own in a
   scenario. Set a **Start offset** so that it begins once the load has ramped up, and leave
   the group time to open the session as well as to measure: the session opens after the
   offset, and its opening time comes out of this group's run time.

The example is complete for this first session:

\`\`\`json
{
  "name": "Shop on the held iPad",
  "protocol": "appium",
  "config": {
    "appium": {
      "server_url": "http://127.0.0.1:4723",
      "session_timeout_ms": 600000,
      "provider": { "name": "local" },
      "capabilities": {
        "platformName": "iOS",
        "appium:automationName": "XCUITest",
        "appium:udid": "{{secret.IPAD_UDID}}",
        "appium:bundleId": "com.example.shop",
        "appium:noReset": true,
        "appium:xcodeOrgId": "YOUR_TEAM_ID",
        "appium:xcodeSigningId": "Apple Development",
        "appium:updatedWDABundleId": "com.example.webdriveragent",
        "appium:derivedDataPath": "/Users/YOUR_MAC_ACCOUNT/apex-webdriveragent",
        "appium:allowProvisioningDeviceRegistration": true,
        "appium:showXcodeLog": true
      }
    },
    "run_logic": { "auto_transactions": "per_action" }
  },
  "actions": [
    { "name": "Open the app", "type": "appium_launch_app", "target": "Shop home", "params": { "mode": "cold" } },
    { "name": "Open the cart", "type": "appium_tap", "target": "Cart", "params": { "ready": "Cart items" } }
  ]
}
\`\`\`

Replace \`YOUR_TEAM_ID\`, \`YOUR_MAC_ACCOUNT\`, both \`com.example\` bundle IDs and the three
element names. \`Shop home\` stands for an element of the app's start screen, \`Cart\` for the
button to tap, and \`Cart items\` for an element that only the next screen has. These names
are accessibility ids: ask the app's developers, or look them up with Appium Inspector, a
separate app of the Appium project.

The first step closes the app and opens it again, so every iteration begins on the start
screen. The app keeps its sign-in.

| Capability | Value |
| --- | --- |
| \`appium:udid\` | the iPad's; \`{{secret.NAME}}\` works too |
| \`appium:bundleId\` | the app's. Do not use \`appium:app\`: on a real iPad Appium may first remove the installed app and its data |
| \`appium:noReset\` | \`true\`: keeps the app and its sign-in between sessions. An installed app is never updated: put a new build on the iPad yourself. The app also stays on its last screen, so begin each iteration from a known one |
| \`appium:xcodeOrgId\` | your team ID. It counts only together with \`appium:xcodeSigningId\` |
| \`appium:xcodeSigningId\` | \`Apple Development\` |
| \`appium:updatedWDABundleId\` | a bundle ID of your own for WebDriverAgent, which no other app has |
| \`appium:derivedDataPath\` | a fixed folder on the Mac, for the built WebDriverAgent |
| \`appium:allowProvisioningDeviceRegistration\` | \`true\` for the first start: it lets Xcode create the signing profile. **It can also add the iPad to your Apple team.** For an iPad that is registered already it adds nothing, but Xcode still needs it to create the profile |
| \`appium:wdaLaunchTimeout\` | leave it out. It is how long the driver waits for WebDriverAgent, its build included, and APEX sets it to two fifths of **Session start timeout**: \`240000\` with the example's 10 minutes, \`72000\` with the default of 3 minutes. The driver really waits twice this value or longer. It starts WebDriverAgent once on a real iPad and twice on a simulator, or as often as \`appium:wdaStartupRetries\` says. APEX divides the time by the number of starts (\`118000\` on a simulator with 10 minutes), but never goes below the driver's own 60 seconds. On a simulator with the default 3 minutes, or with several \`appium:wdaStartupRetries\`, the driver can therefore go on trying after APEX gave up: set a longer **Session start timeout** there. If you write it yourself, yours is used: keep twice the value, times the number of starts, below the session start timeout |
| \`appium:showXcodeLog\` | \`true\`, for the first start only: the Appium window then shows why a build failed |

If you may not use \`appium:allowProvisioningDeviceRegistration\`, run
\`appium driver run xcuitest open-wda\`. In Xcode, choose your team and the same bundle ID
for **WebDriverAgentRunner**, and build it for the iPad once.

##### After the first session

Change the script for all later runs:

- Set \`appium:usePrebuiltWDA\` to \`true\`. Appium then starts the WebDriverAgent it has
  built, so keep \`appium:derivedDataPath\` as it is.
- Remove \`appium:allowProvisioningDeviceRegistration\` and \`appium:showXcodeLog\`.
- Clear **Session start timeout** (\`session_timeout_ms\`), and remove \`appium:wdaLaunchTimeout\`
  if you wrote it.

Go back to the values of the first session, without \`appium:usePrebuiltWDA\`, for one start
after an update of Xcode, iPadOS or the Appium driver, and when the signing has ended.

With several iPads, start each one alone once before you run them together. Their builds
wait for each other, and the first can take longer than the next iPad's session may take
to start. Keep them on the same iPadOS version: WebDriverAgent is built for the version of
the iPad it was started on.

##### What APEX checks and sets by itself

This is for an Appium server of your own (the Local and Generic providers). What you write
yourself always wins.

- **The right device.** With Local, a script for iOS must name the device by its udid,
  and \`auto\` is refused: Appium could otherwise open a simulator. With Generic a missing
  udid or \`auto\` is a warning, also when the script holds \`auto\` beside a udid: Appium may
  then open another iPad. A simulator that the script did not name is refused when the
  session opens. If a lost session on a real iPad is renewed on such a simulator,
  APEX refuses that too but keeps trying, because the iPad may come back.
- **Time for WebDriverAgent.** APEX sets \`appium:wdaLaunchTimeout\` from **Session start
  timeout** when that gives more than the driver's own 60 seconds, unless the script writes it
  or names an \`appium:webDriverAgentUrl\`. When the driver gives up waiting, the error names
  the setting to raise. If **Session start timeout** is already at its longest, 10 minutes
  (\`600000\`), and the script does not write \`appium:wdaLaunchTimeout\`, there is nothing to
  raise: the error then says what to check on the iPad, and to look in the Appium log for the
  build or signing error. With \`appium:usePreinstalledWDA\` nothing is built, so the error
  says to check the installed WebDriverAgent instead.
- **Long pauses.** APEX sets \`appium:newCommandTimeout\` to 300 seconds, and warns when a
  think time or the pacing can be longer. Appium ends a session that gets no command for
  that long. Do not count on the device metrics: on an iPad only the battery reading is a
  command, and it can stop during a run. A simulator has none. While the run is
  paused, and while a session waits for its first step, APEX keeps an iPad's session open.
- **The sign-in and the build.** APEX warns when an app file is named without
  \`appium:noReset\` true (the installed app is removed) or with it (the new build is not
  measured), and when \`appium:fullReset\` is on. With \`appium:enforceAppInstall\` false the iPad normally
  keeps the app and its data, but not always, so APEX still warns. The driver installs an
  app file over an installed app only when its build number is higher: a build with the same
  or a lower number is not installed.
- **Again at launch.** The launch check gives these warnings for each group, with the
  scenario's and the group's own settings in place. It also warns when two groups on one
  Appium host can use the same WebDriverAgent port: when a port that one of them writes
  is also one of the other's, or when neither writes one and they may run on different
  load generators. A port written as a secret reference is not compared. A warning never
  blocks the launch.
- **Several iPads on one Mac.** Each session gets its own WebDriverAgent port on the Mac.
  The first session without a device list keeps Appium's default, 8100. Every other
  session, of a list or of another group, gets one from 8110 to 8199. When Appium says
  that another program has the port, 8100 too, APEX tries the next free one, up to three
  ports in all. When the whole range is in use, APEX sends no port: the host is then a hub
  with many Macs behind it.
- **Several load generators on one Mac.** They cannot see each other's ports: write a
  different \`appium:wdaLocalPort\` in each script, outside 8100 and 8110 to 8199. In a
  script with a device list it is the first of as many ports as the list has devices: with
  8010 and three iPads, the session of the first uses 8010, the next 8011 and the last
  8012. The ranges must not overlap, even on one load generator: a port you write is
  used as it is. A list of two or more iPads
  cannot have an \`appium:webDriverAgentUrl\`: every session would go to the WebDriverAgent
  of one iPad, so APEX refuses the script.
- **No session.** APEX stops waiting after the session start timeout, and the error says
  what to check first, also when WebDriverAgent does not start or cannot open a session. An
  error raised while the session opens may hold the device's name. Look at the Mac first: a
  hanging \`xcodebuild\` was the cause in our
  tests. Restarting the Mac is the simple thing to try.

##### What the results say about the iPad

The run report, its exports and the device
timeline show the model, the iPadOS version, the app version, the window size and the
orientation, each only when known. For a run through a server, \`apexctl\`, its CI summary and
its JUnit file also say when a device was a simulator, not confirmed or hot. The device label shows the iPadOS version the script
asks for when it writes \`appium:platformVersion\`; it is better to leave that out.

An iPad whose label does not say so is titled "iPad · <label>"; SLA filters still use the
label.

- When a temperature reading of a real or not confirmed device is missing, the report says
  "temperature not known at the start" (or end). Heat cannot be ruled out for that run.
- A session on a simulator is marked **simulator, not iPad performance**. When neither
  Appium nor the udid says what the device is, it is marked **device not confirmed**. Runs
  from before this was recorded, Android devices and device clouds have no mark.
- When iPadOS reported the thermal state \`serious\` or \`critical\` at the start or the end
  of the session, the report says "The iPad was hot; it may have slowed itself down". Let
  it cool and repeat the run. When a lost session is renewed on the same iPad, the start
  reading stays the first one, unless the iPad is \`serious\` or \`critical\`, and hotter, at
  the renewal.
- These marks stand beside the verdict in every report profile and in the agent brief, and
  each is a finding of its own. They do not change the verdict or the evidence score. A
  report names five devices per mark and counts the rest.
- APEX does not write the iPad's udid, serial number or name into a result, only the
  6-character device tag. What the app itself shows or logs can still hold them, in a
  screenshot or a video for example: see **Where a udid is shown** below.

##### Video of a held iPad

Turn on **Record the device screen** in **iPad setup**, under Runtime settings › Target &
identity (see **Device video and screenshots** under
[Measuring A Real Device Under Load](#measuring-a-real-device-under-load)). It was checked on a simulated iPad only, never on
a real one. A simulator needs none of the steps below.

1. The iPad needs iPadOS 18 or newer.
2. The Mac needs Appium's XCUITest driver 11.8.1 or newer (checked with 12.22.8).
   \`appium driver list --installed\` shows its version. \`appium driver update xcuitest\`
   updates within the same major version only. From 10.x or older use
   \`appium driver update xcuitest --unsafe\`, which needs Appium 3. Restart Appium
   afterwards.
3. The Mac needs a tunnel to the iPad, made with administrator rights. Connect the iPads,
   open a second Terminal window on the Mac and run
   \`sudo appium driver run xcuitest tunnel-creation\`. Leave it running for the whole run.
   Start it before the run: Appium looks for it once in each session.
4. Do not start Appium with \`--relaxed-security\`, or with an \`--allow-insecure\` that lists
   \`xctest_screen_record\`, although Appium's own message proposes it. If you need
   \`--relaxed-security\` for something else, add
   \`--deny-insecure=xcuitest:xctest_screen_record\`. Where the feature is allowed, Appium
   also records without the tunnel, but then it leaves every recording on the iPad and says
   so only in its own log. APEX cannot see that.
5. Use synthetic data and a test account. The video shows everything on the screen, also
   notifications and the sign-in screen while you sign in by hand.

- **It may slow the iPad.** Nobody has measured by how much on a real iPad yet. Before you
  rely on step times from runs with video, run the same script once with video and once
  without, and see how far the times differ. When you compare app versions or loads, use
  runs that all have video on, or all have it off.
- **No video.** When the tunnel is missing, or the iPadOS version or the driver is too old,
  APEX asks once in each session and then goes on without video. The iPad's lane in the run
  report's **Device** area says why, after \`no video:\`. When the video stops during a
  session, for example because the tunnel is gone, it says \`video ended early:\` and why. The
  clips from before that are kept.
- **"Video lost, clean-up needed on the iPad".** A recording could not be stopped or
  fetched, for example because the tunnel or WebDriverAgent stopped, or because the
  session ended: iOS then ends the recording too. A crash of the app does not end it. The
  recording may still be on the iPad, where it takes space and shows what was on the screen.
  The lane names the reason and how many recordings the run took on that iPad. With the
  tunnel running and no test on the iPad,
  \`appium driver run xcuitest cleanup-videos -- --udid\` followed by the udid deletes every
  file that Xcode's test tools keep on that iPad, also recordings and screenshots of other
  people's UI tests. \`--dry-run\` lists only their ids, not what they are, so ask anyone else
  who tests on that iPad first.
- **A recording from an earlier run** that still runs is stopped and thrown away before the
  first new one starts.
- **A secret and a stuck recording.** If the iPad's recording would not stop before a secret
  was typed, and the file stayed on the iPad, the clean-up note says that it may show the
  secret.
- **Playback.** The clip plays in the run report, in a browser or in the desktop app (not
  yet tried in the built desktop app). **Download segment** in the player saves the clip. Use
  it when the clip does not play, and open the file in a video player.

##### What a simulator can and cannot show

It is good for writing and checking a script:
its steps, its next screen's elements and how the results look. It cannot show how fast the iPad
is, whether it gets hot, whether signing and the USB connection work, whether two iPads
share one Mac without trouble, or how your real app and its sign-in behave there.

For load, use a sandbox org of the app's backend, never a Developer Edition org.

#### Compare an iPad with and without load

This answers "does the app feel different while the backend is under load?". One run that
holds both the load and the iPad needs a controller that reaches both this Mac and other load
generators: a shared controller with a generator on this Mac, or a controller you run on the
Mac with generators on other machines (see [Where does APEX Load run?](#where-does-apex-load-run)).
The Desktop workspace runs everything on this Mac. With it, or if no such setup exists, run
the load from another controller and the iPad's script from the Desktop workspace: then A, B
and A2 are three runs of the same iPad script or scenario, started for B while the load is
steady, and you skip the two scenarios and **Include other scenarios** below. Do three runs:
without load (A), with load (B), and without load again (A2). A2 shows how much the figures
move by themselves. If A2 differs from A about as much as B does, the runs do not show an
effect of the load.

**Keep everything else the same** in all three runs:

- the iPad, its iPadOS version and the app build. Check that each report names the same
  version and build: APEX reads them from a real iPad, and otherwise from the script's
  **App version** and **App build**;
- the script and the iPad group's settings;
- orientation and window size, video on or off, and the check for a frozen app on or off;
- power: keep the iPad on its charger, unlocked (Auto-Lock **Never**), with notifications
  and automatic updates off, and let it cool between runs;
- the same Wi-Fi, the same account and data in the app, and the same first screen (a cold
  app launch step gives that).

**Make two scenarios** in one application. "iPad under load" has the HTTP groups and the
iPad's group (role **Observer canary**, one VUser, a **Start offset** past the ramp).
"iPad alone" has only an iPad group with the same name, script and settings. The iPad
should measure only while the load is steady, and a comparison's device rows cover each
whole run of the iPad, so end the iPad group before the load ramps down, for example with
a fixed number of iterations. Remember that
the time the session takes to open comes out of the iPad group's run time. More runs of each
step make a steadier P90: with 20,
two slow ones move it.

**Do not make the load on the iPad's Mac.** Give the HTTP groups to other load generators.
In our simulator tests, single steps on a busy Mac were reported up to 2.5 seconds late,
which would look like an effect of the load.

**The script.** Use one script, unchanged, for all three runs.
\`examples/ipad-with-and-without-load.json\` in the APEX Load repository is one to start from:
a cold app launch and two taps, each naming the next screen's element. Replace the bundle
IDs, team ID, Mac account, element names, app version and build, and save the udid as the
project secret \`IPAD_UDID\`. It is for runs after the
[first session](#the-first-session).

**Read the runs side by side.**

1. Pin A and A2 as baselines (from Results).
2. Open the report of B, choose **Add baseline** on the Compare bar, and pick A and A2. If
   they belong to the other scenario, tick **Include other scenarios in this application**.
   Then choose **Compare selected baselines**.
3. Look at the **Devices** table. For each step and run it has columns for the UI time P90
   (median and samples under it), the failed runs and the successful runs not timed; each
   baseline also has **Change in P90**. With two or more baselines, **Between baselines**
   shows how far their P90s are apart: with A and A2 that is the run-to-run noise.
4. **Read the failed and not-timed counts before the times.** A time covers only runs that
   succeeded and were timed. When the slowest screens start to time out, they drop out of
   the figures and the times can look better. A step that timed out is one of the failed
   runs; this table does not count timeouts apart.
5. Open the report of each run and read **Failed** and **Timed out** beside the times, and **Command P50/P90** (how long the
   tap itself took). The run page has them in **Step timings**; exports have them in **Step
   command times and timeouts**. For the other causes of failure, look at the
   run's errors ([Why a device step failed](#why-a-device-step-failed)).

The two scenarios differ, so the comparison lists the differences and gives no pass or fail
for the iPad's rows: you judge the figures. To fail a run by itself, use
[gates](#device-slas-baselines-and-gates).

**A simulator cannot answer this.** It runs on the Mac, so it shows the Mac's speed and
network, not the iPad's, and it does not get hot. Its results are marked **simulator, not
iPad performance**. Use it to write and check the script.

#### Several devices in one group

One observer group can measure up to 20 devices at the same time. Add them under
**Devices** in the script's Appium settings, next to the device provider
(\`config.appium.devices\`). Each entry names one device and gets one virtual user of its
own, in list order: the first virtual user opens the first device, the second opens the
second. Without a list every virtual user opens the device the capabilities name.

An entry sets one or more of these fields:

| Field | In the editor | Generic, Local | BrowserStack | Kobiton |
| --- | --- | --- | --- | --- |
| \`name\` | Name | sent as \`appium:deviceName\` | the device's name | \`appium:deviceName\` (\`*\` stands for any text) |
| \`platform_version\` | OS version | sent as \`appium:platformVersion\` | the OS version | \`appium:platformVersion\` |
| \`udid\` | UDID | sent as \`appium:udid\` | refused | \`appium:udid\` |
| \`group\` | Device group | refused | refused | \`ANY\`, \`ORGANIZATION\` or \`KOBITON\` |

A field the provider cannot use is refused, because ignoring it could measure the wrong
device. \`{{secret.NAME}}\` is the only reference an entry may hold. This script measures
two lab devices with one group:

\`\`\`json
{
  "name": "Shop on two phones",
  "protocol": "appium",
  "config": {
    "appium": {
      "server_url": "http://127.0.0.1:4723",
      "provider": { "name": "local" },
      "capabilities": {
        "platformName": "Android",
        "appium:automationName": "UiAutomator2",
        "appium:appPackage": "com.example.shop",
        "appium:appActivity": ".MainActivity"
      },
      "devices": [
        { "udid": "emulator-5554" },
        { "udid": "{{secret.LAB_PHONE_UDID}}", "platform_version": "16" }
      ]
    }
  },
  "actions": [
    { "name": "Open the cart", "type": "appium_tap", "target": "Cart" }
  ]
}
\`\`\`

For two iPads on one Mac, write the capabilities of [Held iPads](#held-ipads) without
\`appium:udid\`, and name each iPad in the list:
\`"devices": [{ "udid": "{{secret.IPAD_1_UDID}}" }, { "udid": "{{secret.IPAD_2_UDID}}" }]\`.

For BrowserStack an entry looks like
\`{ "name": "Samsung Galaxy S24", "platform_version": "14.0" }\`. BrowserStack opens a
device by its name, so an entry without one is refused, unless the script names the model
once for all entries that leave it out: \`deviceName\` in the \`bstack:options\` capability,
or \`device\` in **Device cloud options**. That way a list can hold one model on several OS
versions.

**What the list decides.**

- **The device.** Remove \`udid\`, \`deviceName\`, \`device\` and \`avd\` from the capabilities,
  a cloud's own options such as \`lt:options\` included, and the device from **Device
  cloud options**: each names one device for every virtual user, so the script is refused
  with them. The one exception is the BrowserStack model name above, while at least one
  entry leaves its name out. An OS version there is the default for entries that do not
  set one.
- **The number of virtual users.** The group shows it as "3 devices, 3 VUsers" and you do
  not enter it. A scenario follows its script: add a device to the script and the next run
  has one more virtual user. An API or \`apexctl\` request may leave the count out; any
  other number than the list's length is refused, naming both.
- **The role.** A group with a list and no role is an observer.

One udid may stand in a list only once, and \`auto\` is not accepted as a udid. The same
udid on the same Appium server in two groups of one test is refused as well.

**Entries without a udid.** On a device cloud two entries may be equal, which means any
two such devices. A plain Appium server does not choose like that: for Android it ignores
the name and opens the first attached phone that fits. So with the Local provider, a list
of two or more Android devices needs a udid on every entry, and is refused without. A
list for iOS always does, also with one entry, because Appium may open a simulator
instead. With the Generic provider, which may be a grid that does choose, such a list is
accepted. If the server then opens a phone that another device of the group already runs
on, that session is closed and its **Device session** step fails with the reason. A device
keeps its phone while it renews a lost session. Only when two devices have both lost their
sessions, as when a grid restarts, can they come back on each other's phones. This is
checked within each generator. With the Generic provider an emulator's serial, such as
\`emulator-5554\`, is not compared, because every machine of a grid can have one.

A scenario or group override replaces the whole list; an empty one removes it. In a run
that has not started, you can edit a group's list as long as its length stays the same.
While the group runs, its list cannot change.

**The check before the start.** Before a generator gets work, the controller asks the
device provider about the listed devices. No session is opened. Only a definite no stops
the run; it then fails with the group, the device's place in the list and the reason:

| Provider | Stops the run | Only leaves a note |
| --- | --- | --- |
| Generic, Local | nothing: these are not asked | "the availability of its devices was not checked" |
| BrowserStack | no such device; more devices than the account may run at once; user name or access key refused (HTTP 401) | whether the device is free, which BrowserStack does not say; sessions that may queue because others already run |
| Kobiton | no such device; every matching device busy or offline; more entries than matching devices; user name or access key refused (HTTP 401) | anything its device list leaves out |

- A busy Kobiton device is asked about again for up to 20 seconds.
- An answer that is missing or incomplete never stops a run. If the provider does not
  answer in time, answers with another error, or the project's runtime target policy does
  not allow its API host, the devices are "not checked". If it lists a device without the
  name, platform or OS version needed to compare it, that entry is "not known". The run
  report's **Device experience** section shows these notes.
- Groups on one cloud account are checked together, also when their scripts use different
  hub addresses of that cloud.
- A prepared run is checked again when it starts.
- A phone can still be taken between the check and its session.

Each generator then asks the Appium server whether it answers. A server that cannot be
reached, or answers with HTTP 5xx twice, stops the run within about 10 seconds with the
server's host name. This check covers every provider.

**While it runs.** The devices open their sessions side by side after the run has started,
or spread over the group's ramp-up. Opening time counts as run time: when a phone needs a
minute to open, a two-minute run measures it for one minute. A device whose session does
not open ends only its own virtual user; the other devices and the load go on, and the
report warns how many devices never opened. A shakeout, a replay and a single debug
session use the first device of the list. A multi-VUser debug run uses the first devices
and cannot have more virtual users than the list has entries.

**Results per device.** Each device has its own lane, step times, metrics and SLA series
under its device label. When the Appium server reports no udid, the label ends in the
place in the list (\`Pixel 8 · Android 16 · #2\`), so two phones of one model stay apart.
An emulator's label ends in both its tag and its place
(\`sdk_gphone64 · Android 16 · 0a1b2c · #2\`), since emulators on two machines can have the
same serial. A device that never opened is listed by its place, such as "Phones, device 2 (Galaxy S24,
Android 14)", with the reason. Its failed **Device session** step counts as one error. A phone
that was still opening when the time ran out is listed the same way. If the run ended
before a device's turn in the ramp-up came, that device has no lane.

**Where a udid is shown.** A udid you write stays in the script, scenario or execution
plan entry you wrote it in, in script exports and in library bundles. Everywhere else, the
history of a plan's runs included, a listed udid appears only as a 6-character tag, the
same tag as in the device label, or by its place in the list. An execution plan entry does
not accept a tag: enter the udid itself.
The udid and the device name that the capabilities hold instead of a list are treated the
same way. With the Generic and Local providers a listed name is hidden too, since it is
often a serial number. A name that is one plain word (\`Phone\`) or shorter than four
characters is hidden in an error only where the server puts it in quotes, so that
ordinary words stay readable. A name that only says what kind of device it is, such as
iPad, iPhone, Device or Simulator, stays readable. The udid the server reports for a listed device is hidden
in errors too, from then on, for every device of the group. In an override editor a hidden udid reads "device a1b2c3 (kept)":
leave it to keep it, or choose **Replace** to enter another. A tag hides a phone's udid,
but a predictable one, such as an emulator's, can be guessed from it. The host in \`appium:webDriverAgentUrl\`, which is often the device's name, is masked the same way; scheme, port and path stay. An iPad's serial number is hidden in errors too. An error raised while a session opens can still hold the device's name, since APEX learns it only from the open session. Two places are not covered: the result of an **appium_execute** step, and text that an app writes to the
device log. An Appium server
can also name its other attached phones in an error. Those that no group lists stay
readable until the group opens a session on them, and so does a name that only another
group lists. On load generators each generator knows
only the group it runs: a udid that only another group lists, or that only another
generator opened, stays readable there.

**Limits.**

- **Fixed size.** The group cannot have load stages of its own, an open workload or
  at-once initialization, and its VUsers cannot be scaled while it runs. To end it early,
  use **Adjust run** and shorten its duration (not possible when the run's duration is
  fixed): all its devices then stop at once, without a ramp-down. If that time comes
  while the run is paused, they stop when it resumes; if another controller takes the run
  over, it keeps the time.
- **Load shapes.** The stages a load shape gives every group are left out for an observer
  group with a list, and a runtime settings warning says so. The group runs all its
  devices from start to end and does not wind down with the shape. A load group with a
  list is refused instead.
- **Goals and profiles.** A traffic profile cannot map the group, and a CSV-driven
  scenario, which maps every group, cannot hold one. A capacity sweep cannot name it. A
  target TPS needs at least one group without a list, and a group with a list must then
  be an observer. During a run, a group with a list cannot be given a target TPS; neither
  can any other group while a load group with a list still runs. Goals that hold only SLAs
  are allowed.
- **No phone opened.** If a run has only device groups, with a list or without one, and no
  session opened, it ends **FAILED** with "no device session could be opened". That
  includes a run you stop before the first phone has opened; an aborted run stays
  **ABORTED**. For a group without a list a short reason follows. The Appium driver's own
  words are not in the run's error, as they can name the device: read them in the report's
  **Device** tab, in the lane of the virtual user whose session did not open. With
  **Init/teardown once per group**, a shared init whose session did not open has a lane of
  its own, named after the group, such as "Mobile, shared init". If the time ran out while
  the steps of the shared init were still running, the reason says so. A shared teardown whose
  session does not open does not change the run's results: it is only a line in the
  generator's log. Beside a load
  group the run completes, and its report warns that the group has no device results.
- **Lost generator.** Losing a generator that runs one of the devices fails the whole run,
  its load groups included, even when the run tolerates generator loss. The devices are
  not moved to another generator. The launch check warns when both are set.
- **Rendezvous.** A slow phone holds the others at a rendezvous until its session opens or
  fails; a failed phone is no longer waited for. A distributed rendezvous still counts a
  failed phone, so it runs into its timeout every time.
- **Fixed iteration count.** The iterations of a device that never opened are not run and
  do not fail the run. This holds for a group without a list too. The report says how many
  are missing.
- **Parallel steps.** \`control_parallel\` steps are refused in a script with a list: each
  branch would open another session.
- **Several iPads on one Appium server.** Each session of a list gets its own
  WebDriverAgent port. Scripts on different load generators must write their own
  \`appium:wdaLocalPort\`: the first port of the list, whose range must not overlap another
  generator's (see [Held iPads](#held-ipads)).

The BrowserStack and Kobiton paths, the check included, are built from the clouds' public
documentation and tested against fake servers. They have not been run against a live
account. A list of two iPads has been run on two simulated iPads, never on real ones.

#### Device SLAs, baselines and gates

**App launch time** is a step time, so an ordinary transaction SLA judges it: give the
launch step's transaction (for example \`Launch app\`) a response-time SLA at P90, such as
"P90 at most 1,500 ms". Screen transition times are judged by the Appium built-in
target and by transaction SLAs on each step.

**Device metric SLAs.** A metric SLA of the **Device** family judges the series a device
observer reports, one series per device label. APEX Load builds the label from the
device's model, platform version and a short tag, such as \`Pixel 7 · Android 16 · 0a1b2c\`;
copy it from the run report's Device experience section. With no filter the SLA judges
every device and fails when any device fails; the filter \`device_label\` judges one device.
The metrics:

| Metric | Unit | What it judges |
| --- | --- | --- |
| \`app_crashes\` | count | App crashes found by crash detection, as a running total from the start of the SLA window |
| \`app_not_responding\` | count | Not-responding (ANR) events, as a running total. Not measured on an iPad or iPhone unless the freeze check is on (see [App stopped or frozen on an iPad](#app-stopped-or-frozen-on-an-ipad)) |
| \`mem_pss_mb\` | MiB | The app's memory (PSS) |
| \`mem_pss_growth_mb\` | MiB | Memory growth: each reporting interval's memory minus the device's base level, the lower of the average and the last sample of its first interval in the window (the lower sample, when the interval held two) |
| \`cpu_pct\` | percent | The app's CPU use, as a share of the whole device (100 = every core busy) |
| \`battery_drop_pct\` | percent | Battery drop: the highest battery level of the device's first interval in the window minus each later level |
| \`janky_frames_pct\` | percent | The share of janky frames |

The stored device series keep each reporting interval's count, average, maximum and
latest value, not a minimum, so a device SLA judges **Average** or **Maximum** only.
Crash and not-responding counts are kept per reporting interval; the SLA adds them up per
device, so a crash anywhere in the window, also one found after the last step, is
counted. A device's counter covers every reporting interval once crash detection reports
it, so it is never too sparse to judge. The sampled metrics are taken between steps
(every 5 seconds by default), so a device SLA needs **60%** coverage unless you change
it; coverage counts the stretches (30 seconds, or two reporting intervals when they are
longer) that have at least one sample, from the device's first report in the window. It
counts to the device's last report when its virtual user went on to another device or
finished its work, so a device that joined late, finished early or was replaced is judged
over the time it was there. A device that went silent while its virtual user ran on, or
whose session or device server was lost, counts to the end of the window: a few early
samples do not pass a run. A device that left and came back is counted across the gap.

Growth and drop are derived per device label, not per session, so run each device with
one virtual user. When two virtual users report the same label the SLA cannot derive
growth or drop for it. A device with samples in only one interval has no growth or drop.
A session restarted on the same device keeps the base level of the first session, so
growth after a restart is measured from the earlier base.

**The crash gate.** To fail a run on any crash, add a device SLA "Maximum \`app_crashes\`
equal to 0" (or at most 0) that fails the run. A crashing step already fails its own
transaction; the SLA also catches crashes between steps and gates CI on the count.
It does not notice a lost device: when the device server dies mid-run, no crash was
counted and the crash SLA passes. Gate the steps themselves beside it, with transaction
rules: for each device step \`error_count\` 0 and a \`minimum_count\`, and a rule on \`session
renewal\`. [Device gates](CICD_INTEGRATION.md#device-gates) shows how to write
them. On Android a sampled SLA, such as a memory maximum, also works: it is not judged when
the device is lost, which leaves the run **Inconclusive**. Do not add one for an iPad or
iPhone: APEX Load has no memory or CPU reading there, so the run is **Inconclusive** every
time and \`apexctl\` exits 1.

What a device SLA cannot judge depends on where the SLA comes from, as for other metric
SLAs. A scenario's own SLA that cannot judge a device reports it: a **Fail the run** SLA
then makes the run **Inconclusive** (\`sla_incomplete\`; \`apexctl\` exits 1), a **Warning
only** SLA never does. A system default (or a scenario's override of one) ignores what it
cannot match. The exception is a device that reported the metric for too little of the
window: as for every metric SLA, a default that fails the run is then not evaluated and
the run is **Inconclusive**. The cases:

- A run with no device observer group: a default is **Not applicable**; a scenario's own
  SLA is not evaluated.
- No device reported at all (the sessions never opened, or device metrics and crash
  detection were off, or an iPad app was never seen in front): a default is **Not
  applicable**; a scenario's own SLA is not evaluated.
- A device observer whose session never opened while other devices reported: a
  scenario's own **Fail the run** SLA without a \`device_label\` filter counts that device
  as unjudged; a default judges the devices that reported. The same holds for a device
  whose session opened but which reported nothing (device metrics off, and no app to
  watch for crashes or, on an iPad, an app never seen in front).
- A device that reported but has no source for the metric (crash detection off, or an
  iPad app never seen in front, for a crash gate, or a metric the device cannot sample:
  an iOS device samples only battery): a scenario's own **Fail the run** SLA counts that
  device as unjudged; a warning or a default leaves the device out (**Not applicable**
  when no device has the metric).
- \`app_not_responding\` on an iPad or iPhone, unless the freeze check is on ([App stopped
  or frozen on an iPad](#app-stopped-or-frozen-on-an-ipad)). Without it, no events does not mean no freeze: the SLA reads
  "not measured on iOS" and never passes for that device. A scenario's own **Fail the
  run** SLA counts the device as unjudged, so the run is **Inconclusive**; a warning or a
  default leaves it out. In a scenario with both kinds of device, name a measured device
  in the \`device_label\` filter. Results
  recorded before APEX marked such devices keep the answer they had.
- A filter naming a device label that never reported: a scenario's own SLA is not
  evaluated; a default is **Not applicable**.
- Growth and drop are not derived for a label two virtual users share, nor for
  \`__other__\`, the series devices past the summary's 64 labels share: a scenario's own
  **Fail the run** SLA counts that label as unjudged; a warning or a default leaves it out.

Device SLAs are judged while the run is active too, on the controller's recorded
intervals, as other metric SLAs are. Until a device reports, a device SLA is not
evaluated, because its session may still be opening. The live view does not read each
virtual user's steps, so three things are settled only when the run ends: a label two
virtual users share (its live growth can be wrong), a device that never opened or never
reported (a live crash gate can show **Pass**), and a device that was replaced (its live
coverage keeps falling). A run can judge at most 128 metric SLAs and 256 series per SLA,
enough for a matrix of 20 devices.

**Device rows in a baseline comparison.** When the compared runs have device observers,
**Baseline comparison** adds a **Devices** table read from each run report's Device
experience: for each device and step the UI time P90 and median (launch times on a launch step), the samples behind them, the failed runs and the successful runs not timed, and for each device's whole run its memory maximum and crash counts. Rows pair by
device label and step name; when the current run or a baseline gives one label to two
devices (or a device has no label), their rows pair by label, group and virtual user
instead. An iPad or iPhone on your own Appium server pairs by the 6-character tag at the
end of its label, so it still pairs after an iPadOS update, under the label of the current
run. A device or step only one run has is listed, marked as absent from the other
run, and left out of the verdict. When a virtual user drove more than one device (its
session was renewed on another device, or parallel branches used others), its rows are
marked **mix devices**, name the other devices, and get no verdict: a change could be the
device's. Launch steps show how many of the timed launches were cold and how many warm.
When the two runs were not mainly the same mode, or more than 5% of one run's launches
were the other mode, the row is marked **mix cold and warm launches** and gets no
verdict, because the operating system can change the mode and that alone moves the P90.
The memory maximum belongs to the device label, so virtual users that share a label show
the same figure, and the row says so. When crashes were not counted, the row gives the
reason. The figures cover each whole run, not the selected load windows. Add **device ui
p90** or **device launch p90** to the acceptance metrics to judge the step rows with the
latency thresholds; acceptance groups select the device observer group. Each side needs
100 UI times (launch times) of the step, and a step with fewer reports **Too few
samples** instead of a verdict. A step's times cover only the runs that succeeded. When its
share of failed runs is up on the baseline's by the policy's error-rate threshold (1 point by
default) or more, and by at least 3 runs, the row says **More runs failed than in the
baseline** and does not pass: it is **Not evaluated**, or **Regressed** when its P90 got
slower anyway. The same holds when failed plus not-timed runs rise that clearly (runs
whose screen was already there do not count). The
response times of the acceptance metrics, such as the default successful P95, do not pass
either when a device step lost clearly more runs than in the baseline. For this, the runs
of the step are counted over all devices of its group, so another iPad in the baseline
makes no difference, and the share must be up by twice the error-rate threshold (2 points
by default) or more, and by at least 3 runs. For the successful P99 the threshold itself
is enough (1 point by default), because a few slow runs can change it. Launches without a
launch time do not count here, because the response times include them. If you compare
actions and choose a device step for acceptance, only its own runs count. If you choose a
transaction, all steps of its group count, whatever their names, but only when the
transaction itself also lost clearly more runs than in the baseline. If you compare
transactions, one that is judged and itself lost clearly more runs is enough, also when
its losses are spread over many steps. A transaction does not show which of its runs only
had a screen that was already there, so when the number of such runs in the group could
change the answer, the steps decide. In that case losses that are spread thinly over
many steps, with no single step clearly worse, can still pass: check the step table's
**Not timed** counts as well. When the steps decide, a step that clearly lost runs and has no
step of the same name in the baseline, because it is new or was renamed, also leaves the
response times **Not evaluated**. A device session that fails is not a step, so a short
outage alone changes nothing. Three things in the current run do prevent a pass:

- **No device of a selected group measured anything**, for example because no session
  opened, or because an init step failed on every device. Init and teardown steps do not
  count as measured. All acceptance metrics are then **Not evaluated**, also when the
  baseline measured nothing either. An init step that APEX ends before it reaches the device,
  such as one with a parameter that has no value, leaves no failed step and is not seen here. A script that has steps only in init is not affected
  while they all pass and no device session fails. To judge only the other groups, enter
  them under **Acceptance groups**.
- **More devices than in the baseline never opened a session.** The response times and the
  error rate are **Not evaluated** when the share of such devices is up by 2 percentage
  points or more (1 for the successful P99). One device can be enough.
- **Fewer runs were measured**, and a device session or an init step failed, or the data ran
  out. The response times and the error rate are **Not evaluated** when the group's steps (or
  transactions, if you compare those) ran at least 2% less often than in the baseline (1% for the successful
  P99), and at least 3 runs are missing. Only the steps or transactions chosen for acceptance
  count, over all devices of the group. Init and teardown steps do not count.

These are the default limits. They follow the error-rate threshold: twice its value, and
once for the successful P99. A failed session of a group's shared init is listed as a
warning and is not counted as a device.

When the report of a
run cannot be read, the response times of a group that ran on an iPad or iPhone on your own
Appium server are **Not evaluated**, because nothing shows whether the devices were in the
same conditions. The other way round, when the baseline lost clearly more runs than the
current one, a slower P90 is **Regressed** only if the extra lost runs are few (up to about
5% of the timed ones) and the P90 is also clearly slower than the baseline's P95.
Otherwise there is no verdict, because those runs could explain the difference. This
covers only the step rows. The response times of the acceptance metrics, such as the default
successful P95, are then still judged on the timed runs alone, as for HTTP rows, so they can
read **Regressed** when the new build only fixed runs that timed out before. A command-only step (one that never settles on a screen)
has no UI time and is not judged, but clearly more failed runs still do not pass. A launch step is judged only by **device launch p90**;
when all its launches failed in one run it has no launch time there and is **Not
evaluated**. Each baseline counts on its own: a requested device metric that no step
could judge against one of them leaves the verdict **Not evaluated**, never passed, and
the acceptance evidence names that baseline. When step times may include the driver's
wait for a still app (\`appium_idle_wait_included\`, see [Timing on an iPad](#timing-on-an-ipad)), the
comparison says in which run. If only one of the two runs has such times, the row is
marked and its time gets no verdict, because the difference can be the wait and not the
app. If both have them, the time is judged. The same applies to a transaction row that is
or contains such a step, and to the average response time in the release trend. For an
iPad the comparison also lists, above the table, each run whose device was a simulator,
not confirmed or hot, and how the iPad's conditions differ between the runs, including whether the screen was recorded in one run only. Setup differences are stated once above
the table, not in every row. A row whose
iPad had another iPadOS version, window size or orientation, or was hot in one run only,
is marked **Device conditions differ** and gets no verdict. That holds too when the other
run did not record its thermal state. A smaller thermal difference, such as nominal
against fair, is only listed. The transaction rows of that iPad's group are marked the
same way: their response times get no verdict, their throughput and error rate do. So are
those of a group that had another iPad in the other run, when the model differs or is not
known in both runs, also when the iPads only changed places between two groups. When the
models are the same, the change is only listed. Other groups are judged as usual. Another iPad, or a simulator instead of the iPad, has another
tag: its steps are listed as absent from one run, and the list above the table names both
devices and what differs between them. On an iPad, a
transaction row's samples leave out the runs that were not timed. Its
throughput and error rate count every attempt and need 100 attempts on each side; its
response times need 100 timed ones. The comparison's CSV and the report's
baseline section list the device rows too. A device observer that runs one iteration a
minute with five steps needs well over an hour and a half to time 100 runs of each step;
size the observer's iterations or the run so each judged step runs 100 times.

A device label that ends in a list position, such as \`Pixel 8 · Android 16 · #2\`, names
the second entry of a [device list](#several-devices-in-one-group), not a particular
phone. The emulators of a list always have such a label. If the list was reordered
between the runs, its row compares two different phones; the table says so under the
label.

The comparison shows each run's app version and build beside its release, when the run
recorded one. A different app build is what such a comparison is for, so it is not a
setup difference and does not affect the verdict.

### Sizing From A Goal

If you know the throughput you need but not the VUser count, use the
**build-from-goal** (Little's Law) sizing panel. Give it a target throughput or
latency, and APEX Load reverse-calculates a recommended VUser count.

The arithmetic is worth understanding, because it tells you when the recommendation is
wrong: concurrency ≈ throughput × response time. Assume one transaction per iteration and no think time. At 50 TPS, a fixed 5 s start-to-start pacing interval requires about 250 VUsers while the work fits inside the interval. A 5 s post-iteration delay plus 400 ms response time instead requires 50 × 5.4 = 270 VUsers. Reducing that response time to 200 ms yields 260 VUsers, not half as many. Include think time and all actions when sizing an iteration, and distinguish request, transaction and iteration throughput. Resize from measured behavior under load. Always **validate the load model** before saving. The validator catches settings that
would fail at run time — an invalid source IP, a group referencing a script that no
longer validates, a duration shorter than the ramp.

## Launching A Test

Once you have a scenario, launch a run from the **New run** page (or directly from a
scenario).

1. Confirm your scope, then choose the scenario. Once you choose one (or arrive from
   the scenario builder or the library with one), the list folds away and the
   scenario's card shows its script groups, where **Edit settings** changes a group for
   this run only. **Change scenario** opens the list again; the card's **More** menu
   holds its history and Archive.
2. Confirm the target application and release — this is what the release trend keys
   off. A run in your workspace's application starts at your workspace's release,
   unless the scenario is assigned to other releases of that application; then you
   choose, with the assigned ones marked.
3. Apply any run-time overrides (base URL, environment values, data-pool selections,
   and per-group parameter overrides). The **Inputs** panel shows per-group data needs
   with their effective sources alongside each parameter and the layer that set any
   overridden field; override dialogs apply changes with **Apply to this run** so the
   scenario default stays unchanged. Global run settings has quick-edit cards for the
   run defaults; every other runtime setting is under **All runtime settings** in a
   group's **Edit settings** (see
   [scope decisions](RUNTIME_SETTINGS_PARITY.md#new-test-run-defaults-are-quick-edit-cards)).
   Monitor bindings, [metric SLAs](#metric-slas), Elastic and Dynatrace capture and
   trace context are under **Monitoring for this run**, folded unless one needs
   attention.
4. Choose to start now or schedule a start time. If something blocks the launch, each
   reason you can fix on the page links to its field. The launch review lists each
   data binding: a read-only data pool, or a live table with where it starts and what
   happens to it at the end. A live table that writes back to its data pool is flagged,
   because that run changes the data pool. When Start now is unavailable, the reason sits
   right under it. If other runs are only using the capacity for now, **Create Queued
   Run** starts this one as soon as capacity frees up. A run larger on its own than the
   project's VUser limit (or its pool's quota) can never start, so it can't be queued
   or scheduled. Lower its VUsers, or ask a project administrator to raise the limit
   under [Project limits & quotas](#/settings?setting=limits) or to approve it as an
   execution plan run.
5. Start.

A queued run's page shows **Effective runtime settings**: the settings each group will run
with, in the runtime settings editor's groups, each marked with where its value comes from
(**Group override**, **Scenario default**, **Script value** or **Engine default**). A project
secret reference shows the secret's name, and other credentials stay masked. Where the
script values are not known, as in a finished run's report, manifest and archive, the block
reads **Runtime overrides** and lists what the run's overrides set. How overrides from
the scenario, its groups, a run and a plan entry combine is described in the
[runtime override rows reference](RUNTIME_SETTINGS_PARITY.md#runtime-override-rows).

Three things can happen between "start" and "running":

- **Scheduled start.** Instead of starting now, pick a start time and a timezone. APEX
  Load stores the run as a reservation (\`RESERVED\`) or a scheduled run (\`SCHEDULED\`)
  and begins execution at the chosen window.
- **Shakeout / canary.** If the scenario requires a shakeout, APEX Load first runs a
  single-pass canary of each script group (\`SHAKEOUT\`) before committing the full load.
  A clean shakeout promotes the run automatically; a failing shakeout parks it in
  \`SHAKEOUT_REVIEW\` so you can inspect the evidence and either override and continue or
  cancel. For a device script the run shows a short reason, such as
  \`the step "Search" failed: no element matched within 15s\`. The full error, if it was
  recorded, is in the audit log, which a system administrator can read. Each group has 30 seconds, so open a new iPad once before the run: a first
  WebDriverAgent build takes minutes. This is the single most valuable safety net in the product: a broken script
  fails one canary user instead of a thousand.
- **Capacity preview.** Before a large run, APEX Load estimates the generator capacity
  it needs so a shortfall surfaces before the run starts rather than halfway through
  the ramp.

## Run States

The status badge shows the raw state name. These are the ones you will see:

| State | Meaning | What you can do |
| --- | --- | --- |
| \`QUEUED\` | Accepted, waiting for capacity or a start command | Start, abort |
| \`RESERVED\` | Holding a launch window that has not opened yet | Start, abort |
| \`SCHEDULED\` | Will start automatically at its scheduled time | Start, abort |
| \`PENDING\` | Awaiting admission | Abort |
| \`STARTING\` | Transient: the controller has accepted a start and is launching the run | Wait; abort if it does not advance |
| \`SHAKEOUT\` | Running the single-pass canary | Abort |
| \`SHAKEOUT_REVIEW\` | The canary failed; waiting for a human decision | Review evidence, override and continue, or cancel |
| \`INITIALIZING\` | Generators are starting and VUsers are being placed | Stop, abort |
| \`RUNNING\` | Under load | Pause, stop, abort, scale, adjust goal targets |
| \`PAUSED\` | Held between actions | Resume, abort |
| \`STOPPING\` | Graceful stop in progress — teardown and archive finalization | Abort |
| \`COMPLETE\` | Finished normally | Read the report |
| \`FAILED\` | Finished with an execution failure | Read the report and the error evidence |
| \`ABORTED\` | Force-cancelled | Read whatever was archived |

\`COMPLETE\`, \`FAILED\`, and \`ABORTED\` are terminal. Note the spelling: the terminal
success state is \`COMPLETE\`, not \`COMPLETED\`.

## Monitoring A Live Run

Open the **Command Center** to see active runs in your selected project, application,
and release. With no release selected, the overview includes all releases in that
scope. Search by name or reference, filter by status, and sort by attention, newest,
or name. Each row shows run status, waiting reasons, load, throughput, cumulative
error percentage, timing, and metric freshness. Elapsed and remaining time leave out
time spent paused, which a run makes up after it resumes; remaining time is an
estimate, and a paused run shows Paused instead.

When there are no active runs, choose **New run** or **Browse scenarios**. New run
requires permission to manage tests. Select a release before opening Results; if
none exists, open the Repository to configure the workspace. A failed refresh shows
an error and Retry instead of claiming the scope is empty; previously loaded runs
remain visible with their last update time.

Select a run to open its live controls. The run ID stays in the URL for reloads and
sharing. Use **Current run** to switch runs or **All active runs** to return to the
overview. Staged target edits are retained separately for each run while this
app session remains open; reloading clears those unsaved edits. The selected
run streams metrics over WebSocket, while the overview refreshes periodically.

The right sidebar pairs the **OPS View** and **Graph Wall** toggle with a collapsible
tabbed companion panel:
- In **OPS View**, **Details** holds error drill-down and the capacity snapshot, and **Help** explains the active table and scaling controls.
- In **Graph Wall**, **Details** replaces floating chart cursor overlays with a synchronized readout of visible graphs (holding the last hovered sample when you move into the sidebar so you can scroll, with **Follow live** to return to live values), **Groups** toggles group visibility, **Options** adjusts display window, layout, granularity, and units, and **Help** updates for the selected graph group. Switching away from **Details** or collapsing the sidebar restores chart hover tooltips.

From the Command Center you can also control the run while it is in flight:

| Control | Available when | Effect |
| --- | --- | --- |
| **Start** | \`QUEUED\` or \`RESERVED\` | Begins execution now |
| **Pause** | \`RUNNING\` | Holds every VUser between actions. Paused time does not count against a run's duration: the run makes it up after it resumes, so it ends that much later |
| **Resume** | \`PAUSED\` | Releases the hold |
| **Stop** | \`RUNNING\`, \`INITIALIZING\`, or \`PAUSED\` | Graceful: finishes the action in flight, skips later actions and think time, runs teardown. The run stays \`STOPPING\` until generator teardown and archive finalization complete |
| **Abort** | Any non-terminal state | Force-cancels active work immediately |
| **Adjust run** | \`RUNNING\` | Changes the remaining duration and each group's load — its VUser count, or its throughput (TPS) target in goal-oriented runs — instantly or over a ramp |

Pause and Stop become unavailable once a run enters \`STOPPING\` — from there only Abort
remains.

Each run control asks for confirmation first, and **Adjust run** opens one dialog where you can review live group telemetry alongside proportional target indicators, adjust per-group VUser or TPS targets (choosing **Immediate** or **Gradual** ramp transitions), extend or shorten duration (unless pinned to \`stop_at\`), and preview server capacity before choosing **Apply changes** (showing projected scenario duration, peak VUsers, recommended generators, scenario end time, and per-group **Planned end** cells). You can also open **Runtime settings**, **Inputs**, or **Open script** directly from any group's action menu in the **Groups** table or inside **Adjust run**. Once the page scrolls past the run controls, they fold into one row (the run, its load, throughput, time, errors, active alerts/events, and the controls) that stays at the top.

In **OPS View**, the **Run event stream** panel pairs beside **Load model** to keep a chronological feed of SLA threshold alerts (with inline **Ack** / **Ack all** and resolved duration summaries), statistical anomalies, error pattern surges, generator or capacity pressure, runtime adjustments, and run notes without shifting the layout above charts or tables. When viewing **Graph Wall** or scrolled down the page, the **Alerts** pill in the run control shelf opens the same event stream in an anchored popover.

Watch throughput, response-time percentiles (p50/p95/p99), and error rate together.
Live throughput and error rates count requests once the run has sent any, as the
run report does, wherever a running run is shown (the Dashboard, the Command Center
overview and the run's own pages): a script without transactions still sends
requests, and the transaction that wraps each of its iterations fails whenever any
request in it does. A run that sends no requests is counted in transactions, and a
goal-oriented run's throughput stays in TPS, the unit of its targets. Every label
names what it counts and its window: on a run's Command Center page rates are
averaged over the last 10 s (the overview and the Dashboard show the last sample),
error rates and counts are run to date, and the **Transactions** table lists each
transaction's own TPS and the last sample's counts, with the group that ran it: a
transaction more than one group runs has a row for each group's share. (A generator
that predates group shares leaves its transactions without a group.) When request counts would
cover only part of a run — a generator that predates them is in the fleet, or
another controller took the run over from stored history — they are left out
rather than shown as run to date, and the page counts that run in
transactions.
A goal-oriented run — Goal-Driven or Traffic Profile — holds each group to its TPS
target in both directions. The goal controller adds VUsers when a group falls short,
and the engine spaces each group's iterations so its attempted transactions — passed
and failed — do not run past the target, which VUser counts alone cannot do once one
VUser is faster than the target. Counting failures means a target that starts failing
is never offered more than the requested rate; the controller holds its VUsers rather
than adding more, and the run still judges attainment on passed transactions, so a run
with errors reads as under target while its attempted TPS (reported by the API as
\`attempted_tps\` when there are failures) is on it. A traffic profile starts at its first point, so the seed VUsers wait rather
than run flat out. A TPS traffic profile's rate follows every point of the profile at
once, because the engine's rate limit moves with the target. Its VUsers do not follow
every point: each group is sized for the highest target from a minute ago to a few
seconds ahead. VUsers are added shortly before a rise and released only when the
target has stayed lower for a minute (or four of the group's calibrated cycles, if
longer), so a profile that swings every few seconds keeps the VUsers of its high
steps through the low ones instead of stopping and starting them, and logging them
in again, at every swing. Meanwhile the VUsers a low step does not need wait for
their turn. A profile group gives up early the VUsers it holds beyond its
current target (or beyond a rise it is seconds from) when **Max VUsers** would
otherwise keep another group from its own rise. On the run's **Scenario setup**
tab, the planned load chart draws these planned VUsers for calibrated groups
beside the target TPS; a group with no calibration result is drawn at its
starting VUsers, since it is sized from what the run measures. The run is judged over the last 10 s: it warns when it is 5% or
more over or under its target, Command Center shows each group's target, its gap
("4.0% under", "12.0% over") and, for a traffic profile, its point in the profile
and the next change, and states the VUser guardrail once for the whole run. The
run report's scorecard then shows the throughput delivered against its target and how
many 10-second windows were within ±10%, over or under it.

**Calibrate scripts before load starts** (step 2 of the goal worksheet, or the
**Calibration** section of a TPS traffic profile's run settings) probes each
group before the load clock starts. This sends real traffic to the system under
test: the group's script first runs one warm-up iteration with one VUser, then
about 20 seconds at roughly 5% of its peak target (one or two VUsers; up to a
minute for a script with long iterations), then about 30 seconds at roughly 18%
(at most 25 VUsers), always held to that rate by the throughput cap. A goal
worksheet group's peak is its target TPS; a traffic-profile group's peak is the
highest point of its mapping, so a TPS profile can be calibrated without an
uploaded ART series. Groups are probed one after another, so the run stays
INITIALIZING for about a minute per group before the load clock starts; Command
Center's status line shows which group and step is running. From the two steps the controller
measures the transactions one iteration records, the iteration time unloaded and how
fast it slows with load, and projects the iteration time at the peak. It then:

- seeds the throughput cap with the measured transactions per iteration, so the
  first iterations are spaced correctly;
- fits a calibrated cycle at least (1 + headroom) times the projected peak
  iteration time and 2.5× the unloaded one. **Calibration headroom** (next to the
  toggle, 0–200%, default 25%) sets how much longer than the projected iteration
  the cycle is: more headroom absorbs more latency growth but needs more VUsers;
- with **Apply the calibrated cycle as pacing** on (the default), applies that cycle
  as \`random_interval\` pacing, ±10%, to groups whose pacing you left unset. Pacing
  you set yourself is never replaced. When a group's starting VUsers cannot hold
  its starting target at that cycle, the run raises them to the recommended
  starting VUsers or shortens the cycle until they can (the controller adds VUsers
  as the target rises); a group that would be left with less than a quarter of an
  iteration idle runs unpaced. **Max VUsers** bounds the whole run, so each group's
  cycle is fitted to its share of it, by peak target; when the share cannot carry
  the cycle, the cycle is shortened to fit and the receipt says pacing can no
  longer absorb rising latency (capacity limited).

A group that cannot be probed runs as it would without calibration: open workloads,
scripts with rendezvous points or live tables, scripts that fail (the receipt keeps
the error, with secrets removed), scripts that record no business transaction, and
Java and browser groups of distributed runs. Calibration is off unless you turn it
on; the scenario editor turns it on for you the first time you give a scenario a
TPS traffic profile, and you can turn it off there. **New Run → Run timing** has
the same checkbox for one run: it starts at the scenario's setting, and changing
it there leaves the scenario as it was. The time calibration is given (about a
minute for every load group, whether or not its probe ends up being skipped or
a stored result reused; the page shows the controller's figure) is part of the
run's window: the window check, a scheduled or reserved run and a timeslot all
count it, and a run with a stop time plans a load that much shorter, so it still
ends by the stop time. Time calibration does not use goes back to the load,
up to the length of the run's traffic profile. Schedules use the scenario's
setting, and their slots leave room for it. The probes always run on the controller, also for distributed runs, whose
generators then receive each group's calibrated pacing and transactions per
iteration; when the controller's network path to the system under test differs
from the generators', the measured iteration times may too. A later run of the same
scenario reuses a group's receipt, while the controller still holds the earlier
run, if the script, the group's peak target and its share of **Max VUsers** are
unchanged.

The run report's **Groups and configuration** card lists the receipts under **Goal
calibration**, one column per group: transactions per iteration, the warm-up
iteration, each step's rate, iteration time and response time, how much the
iteration grew between the steps, the latency slope, the projected peak iteration,
the headroom, the calibrated cycle and think-time cushion, the recommended peak and
starting VUsers and VUser bounds, the starting VUsers the run applied and the
pacing it applied, with capacity-limited warnings and the reason a group was not
calibrated. A receipt says whether it was measured in the scenario editor or by
the run when the controller records it. When calibration was off for the run, the
card says the stored receipts were not used.

**Auto-calibrate scripts now**, under the toggle, measures each group's saved script
from the editor instead, with shorter steps. Clicking it turns calibration on; if
you turn calibration off afterwards, it stays off, and receipts that arrive later
are stored without turning it back on. It first lists the hosts the probes would
contact and asks you to confirm before any traffic is sent. If the script is saved
again before you confirm, the probe is refused and you plan it again, so traffic
goes only to the hosts you saw. A script whose hosts are known only while it runs,
and Browser and Java VUser scripts, are calibrated only when a run starts. Opening
another scenario, starting over or leaving the builder cancels a probe in progress,
and nothing it measured is written into the other scenario; one probe runs at a
time. The controller runs a limited number of probes at a time, overall and per
project; when it is busy the worksheet says so and you try again shortly.

After probing, **Calibration results** shows the same per-group table as the run
report (without the run-only rows), or says the receipts are stored but not used
while calibration is off. The receipts are saved with the scenario, so its runs
reuse them and start without probing while the library script, the peak target and
the **Max VUsers** share are unchanged, and the run sets no runtime settings or
parameter overrides for that group. In **Always** mode every run probes again.
When the receipts suggest VUser bounds, **Use recommended VUser bounds** sets **Min
VUsers** and **Max VUsers** to the sum of the groups' suggestions; nothing changes
until you click it, and the worksheet then states the old and new values.

When a goal run's consumers find a live table empty, more VUsers cannot raise its
throughput. If every iteration draws from the table (next, pop or lease), the
controller holds its scale-up and Command Center says so under the run's figures. If
the table is read by explicit script actions, it keeps scaling and notes that adding
VUsers helps only where producers are short. Runs that use live tables also show a
**Live tables** panel in Command Center with each table's available and leased rows,
waits and unknown outcomes; **Inspect live tables** expands row previews,
operation counters and finalization controls inline inside Command Center. Live
connection health, telemetry policy & stage budgets, protocol diagnostics (gRPC,
WebSocket, Java HTTP, Kafka/Event Hubs messaging) and live external monitor timelines live in
Command Center's **Diagnostics** tab. Opening **Advanced run details** shows only
the static scenario setup, compiled scripts, bound data inputs/secrets, controller/generator
topology and external data-source connections organized across five tabs (**Scenario & schedule**,
**Groups & scripts**, **Data & inputs**, **Controllers & generators**, **External data sources**).

A browser group's pages request every document, script, image and style they load.
A run that mixes browser groups with others keeps one Requests/s, the same on every
page, and Command Center's summary says how much of it comes from browser pages; a
run of browser groups alone leads with journeys per minute (a dash until 15 s of
samples have arrived). A journey is one iteration of the group's script, passed or
failed. A **Browser groups** panel lists each browser group's journeys per minute
(1 min avg), its page requests per second, and the pages' Web Vitals (LCP, FCP, INP,
CLS and TTFB at p75) as they are published, and the **Groups** table adds a
Journeys/min column. LCP, FCP and TTFB describe page loads: a step that stays in a
page an earlier step loaded (moving through a single-page app such as Salesforce
Lightning) adds its INP and layout shift, not the load again. A browser group that keeps its
browser session across iterations runs its first iteration cold, starting the app, and the
rest warm; SLAs judge the warm iterations (a transaction SLA rule can judge \`all\` or only
\`cold\` ones instead), and the run report's **Browser metrics** section shows each
transaction's cold and warm times side by side. A group that simulates a new user each
iteration starts every iteration cold, and its SLAs judge every iteration. To give each
browser observer its own user, list one identity per observer in the script's
\`config.browser.session\`: with a storage-state pool each observer's browser starts signed
in with its identity's exported storage state; with \`salesforce_jwt\` each observer is
signed in as its username through a Salesforce connected app with a certificate (its
\`jwt\` settings name the app's login URL, consumer key and private-key secret), with no
password or MFA prompt; with login steps the script's sign-in uses
\`{{identity.username}}\` and \`{{identity.password}}\`. The secrets are project secrets
named in the script, and a run with more observers than identities fails before it
starts. Give a storage-state pool or a \`salesforce_jwt\` session a \`preflight_url\` to
have every observer open that page before the run starts: observers whose sessions have
expired, or who cannot sign in, fail the run before ramp-up, named, so you can export
their storage state again or fix the connected app. \`start_gap_ms\` spaces the
observers' starts to stay under the target's sign-in limits. An observer sent back to
sign in during the run fails that iteration as **Observer session lost** in the error
charts. The launch review warns when an observer's user also appears in another group's
data or in a second observer group: give observers their own users, so their timings
don't share sessions or record locks with the load. For a Salesforce qualification run,
\`config.browser.ept_calibration\` reads Salesforce's Experienced Page Time counter after
each step, and the **Browser metrics** section sets it beside the step's own time. Page timings and Web
Vitals, like the interaction evidence on
the run report's **Browser** tab, are recorded only when **Capture document navigation
metrics** (and **Capture interaction evidence**) is on in the browser script's Runtime
settings › Errors, logging & diagnostics (**Page timings and Web Vitals** on a scenario
group); a scenario's or group's own browser runtime settings
replace the script's, these two included. Both are off by default and need
generators that support browser evidence. The run readiness review names the browser
groups that will capture none and where to turn them on, and empty panels name the
setting.

A run with [metric SLAs](#metric-slas) shows them as it goes. **Metric SLAs so far**
lists each one with its status so far (**Within limit so far**, **Breaching so far**,
**Warning so far** or **Not enough data yet**), the value observed so far, its limit
and how many of its series are breaching, and the same list is a **Metric SLAs** tab
beside the Command Center tables. Some limits are also drawn as a dashed line on the
Route Latency chart, where the chart plots the value the SLA judges: a probe total
time limit on the all-targets view and the phase view, route latency and connect
time limits on the phase view's TCP Connect row (for an HTTP or HTTPS target, route
latency is the TCP connect time, not the whole probe), and jitter and probe success
limits on the stability view. A limit pinned to one target shows only while that
target's line does. At most three lines show at once; limits on the DNS, TLS and
first-byte times are listed but not drawn. A monitored metric's limit is drawn on its
monitor timeline only when it is an average, minimum or maximum limit in the series'
own unit, at most three per timeline; provider-pinned SLAs get no line. All of this is **Provisional**: it is judged on the data collected so far,
can change until the run ends, and never stops the run. The verdict in the run report
is the final one.

When errors climb, drill into the live error evidence to see representative failures
rather than guessing — a 500 from your application and a connection reset from an
exhausted generator look identical in an error-rate chart and call for opposite
responses. Each failure is titled by a real example ("expected status 200, got
503"); the signature that groups the similar ones is shown beneath it.

When a run ends, Command Center hands over to the run report's **Verdict**. The
**Setup & evidence** section keeps the plan, groups and events; the run's telemetry budget
receipt is under its **Configuration and infrastructure evidence** disclosure.

## Scheduling Recurring Runs

To run a scenario on a cadence — a nightly regression, a weekly soak — use scheduling.

1. Go to **New run** and switch to the **Schedules** view.
2. Pick a stored scenario.
3. Define when it should run with the visual **cron builder**: a five-field editor over
   a standard cron expression, so you do not have to remember cron syntax.
4. Set the schedule's **timezone**; a new schedule starts in your browser's zone. Type
   any part of a zone's name to find it; each zone shows its current UTC offset and
   time. Schedules fire in their declared timezone, not UTC, so a schedule set to 02:00
   Europe/London fires at 02:00 local time across daylight saving changes. The next
   five runs are listed in the schedule's zone, with your own time beside them when
   your zone differs. When a run's local time falls in a daylight-saving change the
   schedule says so, in the editor and on the saved schedule: a time the clocks skip
   (02:30 on a spring-forward night) does not exist and that run is skipped, and a time
   that happens twice (01:30 on a fall-back night) runs once, at the first. Plan
   schedules, booking windows and data imports (traffic profiles, CSV schedules,
   analysis sources) use the same zone picker; focus it to browse every zone. An
   import's zone is the one timestamps without an offset are read in, and starts at
   UTC, since exported timestamps usually are.
5. Save. Depending on governance settings, a new schedule may enter \`pending_approval\`
   and wait for sign-off before it becomes active.

The **run calendar**, under **Monitoring → Schedules**, shows upcoming and recent
scheduled runs with their scenario labels and release context, so you can see the
week's load at a glance and spot two teams booked onto the same environment.

## Chaining Runs With Execution Plans

When one scenario is not enough — say you want a baseline, then a spike, then a soak,
in order — use an **execution plan**. Manage plans from the **Scenarios** page.

A plan groups several scenario entries with per-entry runtime, data-pool, and parameter
overrides and a run mode (**In parallel** or **One after another**), and runs them as
one coordinated unit. Clicking **Inputs** on an entry opens its overrides dialog
(**Apply to entry**) for per-entry data bindings and parameter overrides: a read-only
data pool override picks a strategy (**Sequential rows**, **Random rows**,
**Unique rows**, or **Each row once**), and any incomplete override row blocks **Apply to entry** in that dialog.
A typical release-qualification plan runs one after another:

- **Baseline** — the standard scenario at last release's VUser count, to produce a
  comparable number.
- **Spike** — a short, steep ramp to two or three times baseline, to find the breaking
  point and confirm recovery.
- **Soak** — baseline load held for hours, to surface leaks and connection-pool
  exhaustion that a ten-minute run never shows.

Each plan's card lists its entries in run order with what each does if it fails.
**Run** starts the plan; **More** holds Edit, Schedules, Approvals and Delete. In the
editor each entry is one row: its scenario, what happens if it fails (stop the plan, or
continue with the next), whether it is enabled, and a **Runtime settings** action that
opens the entry's runtime overrides. Two scenarios with the same name show their
reference keys.

### When A Plan Is Over The VUser Limit

A plan whose peak is over its project's VUser limit runs only with a project admin's
approval. Its peak is the sum of its enabled entries' peaks when they run in parallel,
and the largest one when they run one after another. **Run** says so before it asks;
asking files a request under the plan's **Approvals**, and nothing starts until it is
approved. When a request is already waiting, **Run** shows it instead of asking again.

Each approval lets one run start. Once a request is approved, **Run now** in
**Approvals** starts the plan (so does **Run** on its card); like **Run**, it waits
while a run of the plan is in progress that its overlap setting does not run
alongside. A request keeps why it was asked for, and the decision's reason follows it;
a scheduled run whose request is rejected is skipped and says so. An approval holds
for the plan as it was approved: changing the plan (its name, run mode or entries) or
one of its scenarios asks again for the plan as it is now.

### Where A Plan Files Its Runs

Choose the plan's **Application** and **Release** in the plan editor. Every run the
plan starts is filed there, so it appears in that workspace's Command Center, Results
and release trend. A plan without a release files its runs under **Imported Legacy**,
outside your workspace. A schedule can file its runs under a different release of the
plan's application; it uses the plan's release unless you pick one. While a schedule
uses a release of its own, the plan keeps its application.

Each run a plan starts names its plan on the run's page ("Plan: Nightly regression,
entry 2 of 3"), linked to **Scenarios › Execution plans**.

An entry's runtime settings layer over the scenario's runtime defaults: only the fields the
entry sets change for that run, and the scenario's other defaults, its env values and its
redaction rules still apply. A scenario group's own overrides still take precedence for that
group, and each script's settings apply beneath both. An entry saved before per-field
overrides replaces each whole section it carries (for example all of pacing) and keeps the
scenario's other sections. An
entry with no runtime settings, or an empty \`runtime_overrides\` object, runs with the
scenario's defaults unchanged.

**Runtime settings** on an entry's row opens **Entry runtime overrides**, the same runtime
settings editor the scenario uses, with the scenario's runtime defaults as what each field
inherits. Set only the fields this entry should change, then **Apply to entry** and save the plan. A group's
own runtime settings still win for that group where they set a value. Credentials in an
entry must be project secret references (\`{{secret.NAME}}\`), because a plan stores and
shows its entries as written: a typed password, token or URL credential is refused when
the plan is saved. An entry saved before this rule can show masked credential values;
replace each with a reference or clear it before saving. The
[runtime override rows reference](RUNTIME_SETTINGS_PARITY.md#runtime-override-rows) has
the full rules.

An entry's data pool overrides replace the data a script supplies under the same name; the
scripts' other data, their live tables included, stays as the scripts set it.
In a sequential plan each entry is its own run, so a run-scoped live table starts
afresh in each entry; use a project live table to pass rows from one entry to the
next.

### When A Plan Is Already Running

**If it is started while a run of it is still running** sets what happens when the
plan is started again before its previous run has finished:

- **Skip the new run** (the default for new plans): the new run does not start, and
  **Run** is unavailable while a run is in progress. A scheduled run is recorded as
  skipped.
- **Wait for the running one to finish**: a scheduled run is queued and starts when
  the previous run finishes. **Run** is unavailable while a run is in progress.
- **Start alongside it**: both runs send load at once, and the quota approval counts
  them together.

### Scheduling A Plan

**More › Schedules** lists the plan's schedules. Each starts a run of the plan at the
times its cron expression names, in its own timezone. **Pause from** and **Pause until**
(in your local time) hold a schedule over a date range: no runs start between them, and
the schedule picks up after; leave **Pause until** empty to pause until you clear it. A
schedule that is turned off stays saved but starts no runs. While a schedule's form is
open, its **Cancel** and **Save** are the dialog's only buttons; otherwise **Close**.

### Following And Stopping A Plan Run

The plan's card shows what it is doing: the running entry, with time elapsed and an
estimate of the time left; a scheduled run held for a project admin's approval or
queued behind the previous run; or how its last run ended. **View progress** shows each
entry's state with a link to its run. **Stop plan** stops the runs the plan started
and skips the entries that have not started yet; a sequential plan does not start
another entry.

## Reading Results And Reports

Completed runs live under **Results**. Open one to reach its **Run Report** — the
detailed post-run analysis.

The report is arranged as questions, one section each:

- **Verdict** — did the run pass: the computed verdict, the analyst sign-off, the
  **SLA margin** chart (each criterion's measured value against its limit, worst first),
  the **Run shape** strip (VUsers, P95 and the limit over the run, with breach bands;
  click it to open Performance on that window), the ranked **Findings** and results by
  group and transaction.
- **Performance** — the headline tiles, the synchronized timeline, the **Latency
  distribution** (histogram, percentile curve and heatmap for the selected transaction
  and time window), the SLA scoreboards, the **Scalability** curve (throughput and P95
  by VUsers, with the knee and the SLA crossing; **View as table** opens the load impact
  table), and protocol, journey, messaging and LLM panels.
- **Where time goes** — first **Response time by component over time** (continuous
  stacked bars by DNS, connect, TLS, server and download across the run timeline
  on the active time window and VUsers filter, switchable across Avg, P50, P90,
  P95 and P99 with the interval total line),
  followed by the stacked **time anatomy** (one bar per transaction; select one
  to set the transaction for the detail below), the per-transaction anatomy, the
  **Connections** card (reuse, new-connection cost, HTTP versions), the **Message size**
  chart for SOAP runs, root cause, the phases over time, the one **Iteration replay**,
  the **Exemplar scatter** (click a point to inspect it, drag to narrow the events), the
  **Events** card, business key lookup and execution path analysis.
- **Errors** — error rate by class over time, the recurring error patterns and SOAP
  faults by code and category; the tab shows the largest population's error count, and
  **Show failed events** opens the Events card on every event with errors. A run with no
  errors reads one line, such as "No errors in 31,972 requests and 31,963 transactions." For a device script the patterns give APEX's own short reason, because the Appium driver's words can name the device: read those in the **Device** tab. The error list of a running test gives the same short reason, so the support bundle and **Shared SLA incident history** hold it too. For a debug run of a device script, the support bundle also gives the short reasons; the debugger and its exports show the full error. Downloads give the short reasons too: the dataset, the archive, the transactions file and CSV, the interval summaries file and CSV, the **Download HAR** file of a transaction in the run report, the browser diagnostics ZIP, and the report in every format, JSON included. They also leave out the device's log lines, stack frames and message of an app crash, and keep its kind, its signal or exception class, its counts and its times. So a run imported from a dataset shows only those in its **Device** tab; the full error and the crash's log lines stay with the original run. When a device run's interval summaries hold a driver's words, the dataset and archive ZIPs carry them as JSONL only, without the Parquet copy, and **Download summaries Parquet** is refused for that run: use the JSONL file.
- **Infrastructure** — the load generators' resource peaks, UDP limits and HTTP/3
  preflight checks with their CPU, memory, network, disk and GC lanes; then the **System
  under test**: monitor and observability evidence and imported dashboards, or "No
  server-side monitoring was attached. Server resources were not observed in this run."
  with a link to monitoring setup.
- **Setup & evidence** — configuration and runtime (with a **Targets** card listing each
  host and port the run called), then telemetry and archive integrity. The header names
  the run's environment, or its first target ("Target: host:port") when no environment
  was recorded.
- **Browser** — shown for runs with browser evidence.
- **Device** — shown for runs with a device observer session or an Appium group. A one-line summary comes first; it starts with any device whose session never opened, and why. Then **Step timings** (the worst step first: those that never succeeded, or lost at least 2 runs and more than 1 in 20 to failures or time-outs, then those over their target, then the slowest; **P95 over target** marks a slow one) and **Device outcomes** with the same notes as the exports, then the run's VUsers, response time, errors and device UI time (mean per interval), then one lane per device in
  device-label order on the same time axis, with one cursor across them all. A lane
  draws a bar per step, as long as its UI time, coloured by outcome (passed, failed,
  crashed, app closed or not responding); a bar timed from its command starts when the
  command was sent, after the
  element lookup or a launch's preparation (older archives: at the step's start).
  Markers show launches, crashes and not-responding events (also drawn on the graphs
  above); CPU and memory sparklines (battery or frames from **Lane metrics**) follow,
  with a note when the device was too busy with steps to be sampled (on an iPad or iPhone,
  the reason a metric has no source; a run with one opens on the first view with samples,
  else Battery); and a network
  profile strip when steps ran under one. A session with many steps shows one block
  per iteration; select a block to show its steps (an iteration with more than 500
  steps in view shows its first 500; zoom in for the rest). Steps load two lanes at a
  time; a lane whose steps could not be loaded offers **Retry**. Selecting a step brings its panel into view and shows its UI time, command time, the
  network time to the Appium server, how much the UI time may be high, the time before the
  command was sent, the screenshot and the crash excerpt, and **Play from here** opens the session's
  screen video at the step. In the desktop app a video segment loads only when you
  press **Play from here** or **Load video**. **Download segment** saves the clip, and a note
  says until when it is kept. **Download screenshot** in the step's panel saves its picture.
  Video and screenshots need editor
  access; a viewer sees the lanes and timings. Step times are on the load generator's
  clock, the clock the load uses; a crash excerpt's time is the device's own. A lane
  whose session kept its device log has a **Device log** below the lanes, collapsed
  until opened (editor access; a viewer sees a note). It loads a page at a time and
  filters by level, text and **App only** (the watched app's processes); crash lines
  are marked and listed under **Crashes**: **Go to the crash** shows the crash line
  (whatever the filters, with some lines before it) and selects its step (the crashed
  step whose crash excerpt holds that line, loading the lane's steps if they are not
  loaded yet). Changing a filter keeps the log's place. A marker line shows where
  lines were left out. A note says until when the log is kept. **Download log** saves the
  whole scrubbed log (in the desktop app
  through its save dialog). A lane whose log was not kept says why. Times are elapsed
  from the run's start, or in your time zone (named) on the clock axis. With a
  measured clock offset the log is linked both ways: selecting a step on its lane or
  the timeline shows its session's log from just before it (also when the log is
  opened later; if that page ends before the step, a few more pages are read), and
  choosing a line's time selects the step it falls in, leaving the log where it is. A
  step's crash excerpt lines are marked in the log when they are on the page; without
  an offset, selecting a crashed step goes to its crash line. Long lines expand with
  the arrow before them. When an Appium VUser's device session does not open, the run
  records one failed **Device session** step with the error. Each VUser of an Appium
  group with no device session record, no passed step and no step that reached the
  device gets a lane that reads "No device session record" with its first error
  (reports from before this list show one empty lane per group with no session). One
  lane is one VUser: a VUser whose parallel branches drive devices of their own shows
  every branch's steps in one lane. The **Device** graphs (UI time, CPU, memory) can
  also be added to any timeline from **Graphs**, and a running test's graph wall gets
  a **Device** tab once a device reports CPU or memory, which stays for the run.

A **Compare bar** under the header reads "Compare with: none" until you choose a
baseline with **Add baseline**. With a baseline it names the run and shows a
qualification chip (open its help for the details); **Details** opens the
**Baseline comparison** view, which then has its own tab, **Settings** opens the load
alignment, thresholds and mappings in a drawer, and **Clear** removes the baseline. Charts
draw the first baseline only and the bar says so when there are more. A baseline with
another scenario, planned load or duration reads **Different load plan: compared on
aligned windows** and is still drawn; one from another project or application reads
**Not comparable: overlays off** and is not drawn. Older report links (\`section=summary\`,
\`section=diagnostics\`, \`section=evidence\`, \`section=execution\`) still open the matching
new section.

A run report gives you:

- **Charts and metric breakdowns** — throughput, response times, errors, per-transaction **SLA misses (%)** (derived from weighted \`sum(missed) / sum(eligible)\` across active windows, with breach-budget reference lines and single-transaction latency target lines), and resource
  usage over the run, per transaction and per group.
- **Verdict / pass-fail** against the scenario's SLA gates and per-transaction response-time SLA scoreboard (showing target, must-meet %, provenance source, eligible/missed counts, and \`Not observed\` rows). Authorized users can
  override a verdict; overrides are audit-logged with the reason.
  The **Transactions** population shows one row per script transaction, hides automatic per-request rows (a transaction that sends exactly one request shows it beneath), and counts the headline tiles over script transactions only; choose **All recorded rows** to list every recorded row.
- **Metric SLAs** — a scoreboard beside the transaction one: each metric SLA's result,
  the worst value observed, its limit, how many series breached, and where it came
  from (**System default**, **Overridden in this scenario**, **Scenario** or
  **Provider-pinned**). A row opens to its series. The same rows are in the HTML, PDF,
  Word, PowerPoint and CSV exports, the [report builder](REPORT_BUILDER_GUIDE.md) and the baseline comparison.
- **Load comparison** — compare this run against one or more other runs across TPS, ART, percentiles, errors, or **SLA misses (%)** (whole-run or filtered to a single transaction) to see what
  changed.
- **Release trend** — how this run's key transactions compare across releases of the
  same application, so regressions surface early.
- **Root-cause analysis** — the run's validity, where its series changed, and
  the ranked likely causes, generated from the archived evidence; see
  [Root-Cause Analysis](#root-cause-analysis).

The **Performance** timeline shows elapsed time from the run start on its axis;
switch the time axis to clock time to read your local time, while hover and CSV export
carry elapsed time and the UTC timestamp either way. **Copy link** copies a link that
reopens the report on the same timeline view: its graphs, time window and transaction
scope.
The **Confidence** chip in the report header (High, Review or Low) states evidence coverage, telemetry warnings and run validity once, and opening it lists each coverage finding with the points it cost, the telemetry findings and the run validity, with a link to Setup & evidence.

### Interpret The Outcome

COMPLETE is a lifecycle state: execution ended. Check whether SLA evaluation ran and whether its verdict passed, failed or lacks enough evidence. A technically completed run can breach its SLA; missing evaluation is not an automatic pass.

Metric SLAs feed the same verdict. Each one ends as **Pass**, **Fail**, **Warn**,
**Not evaluated** or **Not applicable**:

| Result | When | Effect on the verdict |
| --- | --- | --- |
| Fail | A series breached and the SLA is set to fail the run | The run fails |
| Warn | A series breached and the SLA is a warning only | None |
| Not evaluated | No series breached, but one series or the whole SLA lacked the evidence to judge (too little coverage, a window that never opened, a pinned monitor whose collection was incomplete, a monitor that declares the metric but reported nothing) | **Inconclusive** when the SLA is set to fail the run; none for a warning |
| Pass | Every series met the limit | Counts as evaluated |
| Not applicable | A system default (overridden or not) whose metric no attached monitor declared or reported in its unit | None; the report counts these in one line |

An Inconclusive run is not a pass: a pipeline gate treats it as a failed gate, not as a
breach. A run judged only by system defaults that all passed is assessed, and passes
when nothing else holds it back; a scenario that
only turns defaults off is still not assessed, and the report of a run from before
metric SLAs shows its monitoring criteria as provider-pinned rows.

Action failures describe unsuccessful work, such as HTTP 4xx/5xx, failed assertions or transport problems. SLA gates evaluate aggregate performance thresholds. Read both, and compare request/transaction counts before comparing error rates.

Request throughput counts protocol requests; transaction throughput counts named reporting units; iteration throughput counts full passes through the script. One iteration may produce several requests or transactions, so do not interchange these units when sizing load.

Percentiles describe the distribution: p95 means 95% of the measured samples were at or below that latency. Compare p95/p99 alongside sample counts, throughput, error rate and test phase. A percentile based on a handful of observations is not a stable baseline.

Reports compute percentiles from every observation up to their exact limits (20,000 per transaction for SLA rules and the transaction tables, while a report's 40 MiB budget lasts) and from a duration sketch beyond them. A sketched percentile is marked ≈ ("approximate" in PDF and Word exports) and is within 0.5% of the value at its rank. In a distributed run, a generator older than duration sketches makes its window's live percentiles approximate, and the run view says so under the percentile bar.

For baseline comparisons, hold target environment, release context, script version, data, load shape, runtime settings and measurement windows constant where possible. Explain intentional differences. Separate warm-up/ramp behavior from steady state, and inspect generator saturation before blaming the target.

The run's validity verdict does that check: \`suspect\` when a load generator stayed saturated at a steady load, \`invalid\` when results were lost (an OOM-killed generator, dropped results, shed arrivals), and \`unknown\` when generator statistics are missing. A closed-model run whose throughput falls while latency rises stays valid; that is the system under test, reported as an anomaly. See [run validity](ROOT_CAUSE_ANALYSIS.md#run-validity) for the rules.

When a generator is lost mid-run, the run fails, and its error names the generator, its region, its groups and how far into the run it was lost. The report still keeps what the other generators collected: **Archive evidence needs review** lists every generator with its region and groups, marks the lost one "Not collected", and says which groups the surviving measurements cover. If the run used live tables, leases the lost generator still held may be redelivered once they expire, and pops it had in flight may have unknown outcomes.

### Inputs

The run's Execution view, the Configuration / Test manifest card, and the archive
metadata display an **Inputs** section recorded from the run manifest. For each group,
it lists data aliases with their source, columns, and row selection, plus each script
parameter with its type, source, and any overridden fields with the layer that supplied
them. Secret, parameter, and row values are never shown; runs created before the
snapshot existed show "No inputs recorded." Archive metadata also includes
**Live data tables** outcomes for the run.

### Report audiences

A report is assembled from a registry of sections, selected by audience. The
run report's **Report audience** control (Executive, Engineer, Audit) chooses
the audience for the page and for every export from it, including a baseline
comparison's exports; the page opens on Executive. API and \`apexctl\` requests
that name no profile get the Engineer report (\`profile=engineer\`).
The control sits in the page header as well as the export dialog, and on the page it only re-weights what opens first (Executive collapses the cards outside Verdict and Performance, Engineer expands every card, Audit opens on Setup & evidence) and never hides data.

| Audience | Contains | Export formats |
| --- | --- | --- |
| **Executive** | Acceptance assessment, executive summary, performance analysis, imported dashboard panels, SLA scorecard, release trend, top risks, generated root cause (leading hypothesis), run context and confidence, recommendations, sign-off | HTML, JSON, CSV, analysis ZIP, PDF, DOCX |
| **Engineer** (API default) | Generated root-cause analysis, findings, data sources and glossary, generator assignment manifest, evidence coverage, schema compatibility, errors, resources, actions, browser evidence, SOAP, network phases and more | HTML, JSON, CSV, analysis ZIP, PDF, DOCX, JSONL, Parquet |
| **Audit** | Acceptance assessment, run identity, authorization and sign-off, governance and provenance, evidence tiers, evidence coverage, change attribution, artifact integrity, report authorship | HTML, JSON, CSV, analysis ZIP, PDF, DOCX |

Section names are the same in every format and audience. A section that does
not apply to the run (browser evidence for a run without browser VUsers, say)
is left out of the HTML, PDF and Word documents and named under **Not
captured for this run** in the contents; the CSV keeps every section.

The Export panel offers **Navigable HTML**, **Print-ready PDF**, **Editable
Word**, **Data CSV** and **Analysis tables (ZIP)**.

PDF is offered only for profiles that declare it; a PDF request against a profile
without it is refused rather than silently downgraded.

### Release readiness and root cause on the report

A run without acceptance criteria has no pass/fail verdict, so the report's
Verdict shows **Release readiness** instead: how the run compares with the
previous run in its release (the release trend).

The Verdict's one **Findings** list ranks each issue once (the SLA breach in the verdict's own words, metric SLAs, error patterns, major data insights, stage throughput misses, the time-anatomy headline, the other data insights, evidence and telemetry, then configuration conflicts). Data insights are rules the server checks against the run's numbers (low connection reuse, time outside requests, generator memory growth, the scalability knee, the SLA crossing by load, a high server share, an unobserved system under test); each links to the card that shows it, and checks that could not run for want of data are listed under a small disclosure below the list. Each finding has a severity, one sentence and one link; the list folds anything past seven under **Show all**, and shows a finding you curated in its generated counterpart's place.
Editors open **Review & sign-off** in the report header for a drawer holding the analyst assessment, the audience commentary (**Edit {Audience} commentary & findings**, for example **Edit Executive commentary & findings**, opens the [report builder](REPORT_BUILDER_GUIDE.md) on the page's audience, where commentary is edited beside the block that prints it) and the run timeline annotations, which asks before discarding unsaved edits (other readers get the same drawer, read-only, as **Commentary & notes**; a reader who may still edit the run's commentary sees the edit button there too); the Verdict section shows the saved assessment read-only beside the computed verdict.
The details rail on the right holds only the run's reference and ID to copy, the selected row's details and contextual help: it stays collapsed until you select something, overlays the page on narrow screens, and leaves the verdict, export and run notes to the page header.
Where time goes has one **Events** card whose source switch reads the captured trace exemplars (slowest first, errors first) or all archived events, opening on archived events when the run kept no exemplars; selecting an SLA scoreboard row filters it to that transaction, and the timeline's time window filters both sources.

Where the project presents root cause, the Verdict's root-cause line names the
leading hypothesis with its confidence; **Investigate root cause** opens it in
Where time goes, and **Review changes** opens the run's **Largest changes** when no
cause is supported. In a baseline comparison, **Analyze root cause against
this baseline** re-analyzes the run against the one selected baseline.

The generated root cause (**Root-cause analysis**) and the **Findings** are
separate sections. Findings are yours: the ones you curate in the report
builder, or the ones derived from the run when you curate none. The
root-cause section is generated: a project that presents root-cause v2 shows
the latest completed analysis, ranked hypotheses with their confidence, the
evidence that would contradict or disprove each, and its limitations;
otherwise it shows the v1 summary. Every format renders it from the same
model, and the analysis ZIP adds \`root_cause_hypotheses.csv\`.

The Executive and Engineer HTML, PDF, and Word exports include the archived
throughput, P95 latency, error-rate, active-VUser, and action-latency charts
when those data are available; the action-latency chart draws the 20 busiest
actions and says so when a run has more. The printable files also include a compact
interval table. Audit exports omit performance charts by profile design.

\`JSONL\` and \`Parquet\` are not rendered report documents — they are the run's raw
archive datasets (transactions, resource samples, interval summaries), downloaded per
artifact for analysis in your own tooling. For a device script, failed rows give APEX's
short reasons, as the run's other downloads do.

The **Analysis tables** ZIP contains row-based CSV files with stable \`run_id\` fields
and a data guide. Executive and Engineer reports include run summary,
transaction SLA, findings, and evidence-gap tables; Audit includes run summary,
artifact integrity, and evidence-gap tables. The existing four-column CSV
(\`section,key,metric,value\`) remains available for integrations using that contract.

### Baselines

Pin a run as a **comparison baseline** for its release so future runs are measured
against a known-good reference. A baseline plus the release trend is what turns "the
API feels slower" into "checkout p95 moved from 420 ms to 890 ms between 4.2 and 4.3".
Runs with device observers also compare their devices step by step; see
[Device SLAs, baselines and gates](#device-slas-baselines-and-gates).

## Root-Cause Analysis

Root-cause analysis reads a run's archive and its monitor evidence and answers
three questions: could the load generators and telemetry carry the reported load
(**run validity**), which series changed and when (**anomalies**, judged against
the run's own steady load levels and, when you choose one, a baseline run), and
which known failure patterns explain the symptoms (**hypotheses**, ranked, each
with its confidence, the evidence that contradicts it and the check that would
disprove it). Everything it shows is generated; your own findings and notes stay
separate.

A project administrator turns it on under
[Settings → Project analysis](#/settings?setting=analysis): computing analyses,
showing them in summaries and reports, analyzing every archived run
automatically, and capturing provider evidence at archive time. A deployment
can also turn these on for a project; the settings page marks those flags.

**Where you see it.** The run report's Verdict has a **Root cause** cell in Run
outcome: the run's validity, then the leading hypothesis, "no cause supported"
with the number of changes, "too little evidence", or the analysis state while
one is queued or running. Its button opens the leading hypothesis, the run's
largest changes, or the analysis in **Where time goes**. Results rows and the
dashboard's recent runs show validity and the leading hypothesis; the dashboard
flags invalid and suspect runs and found causes, and counts invalid and suspect
runs in Release quality. A finished run's Command Center banner states the root
cause too. A suspect or invalid run also appears among the evidence limitations
to review before acceptance.

**Reading the Root cause panel.** The panel says whether the analysis was
automatic or requested, the run's validity, how many series it judged, and a
sentence on how to read the outcome:

- **Supported hypotheses** — open one with **Investigate** to see its symptoms
  and causes on the run's timeline (with onset uncertainty, load steps and
  suspect spans), the symptom's transaction statistics, exemplars with trace
  links, links that open the same window in your APM or log tools, the cause
  series and the matching error patterns.
- **No supported hypothesis** — the panel still draws the run's largest changes
  on the timeline; focus one to look closer. Check **Evidence coverage** for
  what could not be judged: a monitor source that left a gap links to its
  archived evidence.
- **Insufficient evidence** — too few series were measured. Coverage lists what
  is missing; turning on trace context, binding monitor sources or running
  longer at each load level usually helps.

The same marks appear on the **Performance** timeline, where selecting one
opens its hypothesis, and error patterns name the hypotheses they overlap.

**Acting on a hypothesis.** Editors can **Re-analyze** (optionally capturing
evidence afresh, or against the baseline open in **Compare**; **Baseline
Comparison** offers the same), **Record as finding** (adds it to the current
audience's report findings with where it came from), **Annotate timeline** (adds
a run annotation at its earliest symptom) or **Add test note** (opens a note
drafted from it with its link). **Copy link** copies a link that reopens the
same analysis, hypothesis and window for anyone with access to the project.

**Notifications and CI.** Notification routes can subscribe to *Root-cause
analysis completed* and *Run validity suspect or invalid*. CI runs report the
root cause beside validity; see
[Root-cause summary](CICD_INTEGRATION.md#root-cause-summary). The engine, its
rules and its limits are described in
[Root-cause analysis service](ROOT_CAUSE_ANALYSIS.md#root-cause-analysis-service).

## Repository And Shared Assets

The **Repository** page is where you manage the structural hierarchy — applications,
releases and projects. Its catalog lists the project's data pools too, each opening in
Shared assets.

**Shared assets** (under Build in the sidebar) holds what a project's scripts and
scenarios share, one section per kind. What you can change there follows your role:
editors and project admins create and change data pools, live tables, correlation rules and
object repositories, delete saved blocks, and add secrets; project admins also rotate
secrets; viewers see everything and can export data pools.

- **Test data** lists the data pools and the project live tables together, each badged
  **Snapshot** or **Live**. Scenarios bind either by alias and scripts read its rows as
  \`{{data.alias.column}}\`. A data pool's rows are copied by each run when it starts
  (unless a scenario binds the pool as a live table for one run); edit a row in place,
  paste rows from a spreadsheet, or import and export CSV. A project live table's rows
  are read and changed by runs while they run and stay from one run to the next. Filter
  the list to one kind, use **Show archived** to list archived items (hidden by default),
  and **New** to create either kind. **Create live table** on a data pool starts a live
  table seeded once from that pool; a seed is limited to 512 KiB, so it suits pools of up
  to a few thousand short rows. **Save as data pool** in a live table's details goes the
  other way: it copies the table's rows, at one revision, into a new data pool.
- **Secrets** holds the values scripts read as \`{{secret.NAME}}\`, for the project or one
  of its applications (an application's secret overrides the project's of the same
  name). A value is never shown once it is saved.
- **Correlation rules** hold the dynamic-value rules learned from one recording.
  Preview a rule set against another script before applying it; applying saves a new
  script version.
- **Object repositories** hold named page elements that browser scripts reference.
  Seed one from a script's recorded elements, and optionally point that script's
  actions at it. A changed selector is then fixed once rather than in fourteen scripts.
- **Saved blocks** hold steps saved from one script to insert into others: in the
  script editor, select steps in the outline and choose **Save as block**, then insert
  one from **Add action from a block** (its **Manage saved blocks** opens this
  section over the editor). Preview a block's steps here, or delete it. Inserting copies the steps, so a
  block has no users to list, and deleting it changes no script. A domain's feature
  policy can turn saved blocks off.

Each row says what uses it, and each user is a link: the scripts that link a data pool or
live table (opening on the dataset in the script editor), the scripts that
point at an object repository or read a secret, and the script a correlation rule set was
learned from and the scripts it was applied to. A data pool or repository that something
uses cannot be deleted; its Delete lists what to change first. Applying a rule set copies
its rules into the script, so deleting the set changes no script. Rotating a secret lists
the scripts and connections whose value changes before it runs, and a lifecycle change to a
live table lists the scenarios whose runs it affects.

Where a script or scenario uses one of these, the asset opens in Shared assets over the
page, which keeps its place: **Edit in Test data** at the scenario Data step,
**Open data pool** or **Open live table** beside a binding under **Data a scenario
supplies** in the script editor's **Data and parameters** tab, **Manage saved blocks** in the Insert dialog, and **Open Secrets**
in an import's credential review. **Done** closes it — asking first about unsaved work
such as a typed data-pool draft, a live-table definition, a row edit, a lifecycle
reason, or a pending command whose outcome is unknown — and the page underneath shows the
asset as it is now: the data pool's rows, the blocks that are left, the secrets the
import still needs. **Open in Shared assets** leaves for the full page instead.

Old addresses for these (Repository › Shared test data and Live tables, Shared assets ›
Live tables, Project secrets, the Scripts page's Shared assets tab) open the matching
section; a live-tables address opens Test data showing its live tables.

## Settings Reference

Configuration uses task destinations. Use the destination search and check the scope
shown by the page before changing a value. Visibility and editing depend on your
capabilities; a help link does not grant permission.

| Task | Destination |
| --- | --- |
| Theme, editor wrapping, table rows and reduced motion | [Settings → Personal preferences](#/settings?setting=preferences) |
| Controller configuration and deployment limits | [Controller & runtime](#/settings?setting=platform), [Edition & deployment limits](#/settings?setting=entitlements) |
| Domains, projects and application releases | [Domains & placement defaults](#/settings?setting=domains), [Projects](#/settings?setting=projects), [Applications & releases](#/settings?setting=applications) |
| Project limits and usage | [Project limits & quotas](#/settings?setting=limits), [Usage accounting](#/settings?setting=usage) |
| Generator connections and capacity | [Kubernetes clusters](#/settings?setting=clusters), [Generator pools](#/settings?setting=pools), [Standing allocations](#/settings?setting=allocations) |
| Alert thresholds and stop policy | [Alert & stop policies](#/settings?setting=thresholds) |
| Pass/fail limits on route latency and monitored metrics, for every run | [Metric SLAs](#/settings?setting=metric-slas) |
| Root-cause analysis and business-key lookups for a project | [Project analysis](#/settings?setting=analysis) |
| Schedule behavior and notification delivery | [Schedule defaults](#/settings?setting=scheduling), [Notification routes](#/settings?setting=notifications) |
| Archive and recording retention | [Archive & HAR retention](#/settings?setting=retention) |
| Shared input rows, live tables, secrets, correlation rules, object repositories and saved blocks | [Shared assets](#/shared-assets) |
| Authentication, import policy, redaction and secrets | [Access → Authentication](#/access?setting=authentication), [Import credential policy](#/access?setting=imports), [Project redaction rules](#/access?setting=redaction), [Secrets](#/shared-assets?section=secrets) |

Alert/stop policy affects runtime decisions; a run's SLA verdict and lifecycle status
remain distinct. [Metric SLAs](#metric-slas) are the other half: deployment-wide
pass/fail limits judged when a run ends, which never alert or stop a run. They save
with the page's Save, and once a default is saved its family, metric and unit cannot
be changed; to judge a different metric, add a new SLA and remove the old one. Shared data pools provide snapshots to runs, as described in
[Parameters, data & secrets](APPLICATION_USER_GUIDE.md#parameterizing-and-data).
See [Administration](ADMIN_USER_GUIDE.md) for scoped roles and operational responsibilities.

## Automating APEX Load

Everything you can do in the dashboard is backed by a REST and WebSocket API.

### The \`apexctl\` Command Line

\`apexctl\` runs tests locally or through a controller, and is the usual way to gate a
pipeline:

\`\`\`bash
apexctl run --script order-flow.json --vusers 100 --duration 5m
\`\`\`

\`\`\`bash
apexctl script validate --script order-flow.json --format json
\`\`\`

\`\`\`bash
apexctl run --script order-flow.json --p95-latency-ms 800 --max-error-pct 2.5 --junit results.xml
\`\`\`

| Command | Does |
| --- | --- |
| \`run\` | Execute a performance test, locally or via \`--api\` |
| \`ci\` | Run a CI performance gate locally or through a controller |
| \`script\` | Validate or explain a JSON DSL script |
| \`status\` | Print a test's current status and SLA verdict |
| \`wait\` | Block until a started test finishes, then report the verdict |
| \`archive\` | Inspect an archive; \`verify\` checks integrity and \`evidence\` captures a pinned final result |
| \`record\` | Record a browser script with the embedded recorder |
| \`record-agent\` | Start the localhost browser recording bridge |
| \`github\` | Inspect and run GitHub Enterprise sync/check workflows |
| \`import\` | Import Bruno collections or Grafana dashboards |
| \`library\` | Export or import library bundles (scripts, scenarios, results) |
| \`version\` | Print the \`apexctl\` version |

### Gating A Pipeline

Exit codes are designed so a non-zero exit fails the build with no extra scripting:

\`apexctl\` uses one exit-code contract:

| Code | Meaning |
| --- | --- |
| \`0\` | Success: the run passed, or the test reached a terminal state with no failed status and no SLA breach |
| \`1\` | Test or SLA failure: an evaluated SLA breach, terminal status \`FAILED\`/\`ABORTED\`, or (for a local \`apexctl run\`) an engine execution error |
| \`2\` | Usage or configuration error: bad flags or arguments, an unwritable \`--junit\` path, or (for \`ci run\`) a configuration error |
| \`3\` | Controller or transport failure: the controller was unreachable or returned an error, \`status\` could not fetch results, or \`wait\` timed out before a terminal state |

\`apexctl ci run\` maps its outcome the same way: passed is \`0\`; SLA breach, a run the
project's [validity gate](CICD_INTEGRATION.md#run-validity-gate) fails (\`run_invalid\`),
a \`fail_ci\` telemetry acceptance failure (\`telemetry_failed\`), or a run that executed and
then failed or was aborted (\`execution_error\` or \`cancelled\` with status \`FAILED\`,
\`ABORTED\` or \`NO_RESULTS\`) is \`1\`; a configuration error and an unmapped inconclusive
telemetry verdict (\`telemetry_inconclusive\`) are \`2\`; and any other outcome (other
execution errors, timeout, cancellation) is \`3\`. A controller-backed \`run --api\` that hits an observation error is \`3\`.

A controller run's [metric SLAs](#metric-slas) gate the same way. A breached
fail-the-run SLA is an SLA breach (\`1\`). One the run could not judge leaves the result
incomplete: \`apexctl run --api\`, \`status\` and \`wait\` exit \`1\` with \`sla_incomplete\`,
and \`apexctl ci run\` reports \`monitoring_incomplete\` and exits \`3\`. System defaults
apply to pipeline runs too, so a run with no thresholds of its own can be failed by
one. \`apexctl ci run --metric-slas-file\` adds overrides and SLAs for one run; see
[CI/CD Integration](CICD_INTEGRATION.md#metric-slas).

Add \`--format json\` for a machine-readable result object (\`status\`, \`sla_evaluated\`,
\`sla_breached\`, \`sla_details\`, \`transactions\`, \`errors\`, \`tps\`, \`duration_ms\`, and \`device_notes\` when an iOS device was a
simulator or not confirmed), and
\`--junit <path>\` for a JUnit XML report your CI test reporter can render. CLI threshold
flags take precedence over thresholds declared in the script's goal config. The
[CI/CD Integration](CICD_INTEGRATION.md) reference has copy-ready GitHub Actions gates for both
GitHub.com with OIDC and GHES with a scoped API key.

### The API And The MCP Server

- The [API overview](API_USER_GUIDE.md) and [API authentication](API_USER_GUIDE.md#authentication) articles explain the base URL,
  first API calls, service-account keys, and how to authenticate.
- The [API Reference](#/swagger) is the generated route reference.
- The [MCP setup](../mcp/README.md) article covers agent-driven automation. The MCP bridge uses
  service-account auth and adds confirmation guardrails — mutating calls require explicit confirmation, and destructive/admin calls additionally require a reason — with tools covering system, auth, projects,
  scripts, scenarios, runs, reports, scheduling, fleet, data pools, imports, and AI
  assistance.

## Integrations

| Integration | What it gives you | Configured under |
| --- | --- | --- |
| **Prometheus** | Controller and generator metrics scraped into your own monitoring | [Settings → Prometheus test monitoring](#/settings?setting=prometheus-capture) |
| **Grafana** | Import an existing Grafana dashboard so live run panels appear alongside APEX Load metrics | [Monitoring → Dashboards](#/monitoring?section=dashboards) |
| **Power BI** | Per-run publishing to a push dataset for business reporting | [Settings → Power BI](#/settings?setting=powerbi) |
| **Dynatrace** | Native SaaS Classic/Grail test monitoring; separate webhook notifications | [Monitoring setup](DYNATRACE.md), [Settings → Notification routes](#/settings?setting=notifications) |
| **OpenTelemetry** | Opt-in OTLP traces from standalone controller and generators; metrics remain Prometheus, with no native OTLP metrics/log export | Deployment configuration |
| **GitHub / GHES** | Script sync between a repository and a project, plus pull-request checks | [Settings → GitHub](#/settings?setting=github) |
| **AI agent** | Advisory Script Editor Author & Debug companion backed by an admin-configured OpenAI-compatible, Anthropic, or Gemini model endpoint | [Settings → AI agent](#/settings?setting=ai-agent) |
| **Kubernetes clusters** | Register AKS/EKS/generic control planes so an administrator can place generator pools on them with per-pool CPU, memory, and node placement | Admin cluster registry |

Each has its own reference document: [Prometheus metrics](OBSERVABILITY_INTEGRATIONS.md#prometheus-scrape-endpoint), [Power BI](OBSERVABILITY_INTEGRATIONS.md#power-bi-publishing-workflow), [Dynatrace webhooks and monitoring](DYNATRACE.md), [OpenTelemetry](OBSERVABILITY_INTEGRATIONS.md#opentelemetry-tracing), [GitHub integration](CICD_INTEGRATION.md#github-enterprise-integration), [AI-assisted workflows](AI_ASSISTED_WORKFLOWS.md#runtime-settings-ai-agent), and [Cluster connections](CLUSTERS_AND_CLOUD.md#cluster-connections--host-resource-allocation).

## Troubleshooting And FAQ

For operational symptoms — sign-in or 401/403 errors, missing scripts or runs across scopes, recording-agent pairing, non-executable imports (\`external_runner_required\`), capacity refusals, \`SHAKEOUT_REVIEW\` pauses, missing telemetry, archive availability, and pending root-cause analyses — start with [Troubleshooting](HELP_CENTER.md#troubleshoot-a-run).

**A template appears literally in my request, like \`{{fn.timestamp()}}\`.**
The namespace or function does not exist. Check it against the [DSL operator guide](HELP_DSL_OPERATOR_GUIDE.md#choose-data-and-variable-lifetimes) — \`fn.timestamp()\` is not a built-in token; use \`fn.timestamp.iso8601()\`, \`fn.timestamp.unix()\`, or \`fn.timestamp.unix_ms()\`.

**\`{{var.something}}\` is empty after the first action.**
The extractor did not match. Set \`on_miss: "fail"\` on the extractor so the action fails
loudly instead of quietly carrying an empty value into every later request, then replay
and inspect the response body.

**A PDF export was refused.**
PDF is declared per report profile. Switch to a profile that offers it, or export HTML.

**Response times look fine but the error rate is high.**
Check whether the errors are application errors or generator-side failures. Fast
responses plus many errors usually means the target is rejecting requests cheaply — an
auth failure or a rate limit — which is not a performance result at all.

**Numbers differ between two runs of the same scenario.**
Confirm both ran against the same release, with the same data-pool selection and the
same runtime overrides. Then compare them directly with load comparison rather than by
eye.

## Glossary

- **Abort** — force-cancel a run immediately, without graceful teardown.
- **Baseline** — a run pinned as the reference for its release, used by load comparison
  and release trend.
- **Correlation** — capturing a dynamic value from one response so a later request can
  replay it.
- **Data pool** — a project-scoped, reusable set of rows bound to a scenario.
- **Generator** — a worker that drives VUsers. Runs are distributed across the fleet.
- **Group** — one script plus its VUser count and ramp inside a scenario.
- **Load zone** — a placement region; groups can be distributed across zones by weight.
- **Metric SLA** — a pass/fail limit on route latency or a monitored metric, judged
  when a run ends. A system default applies to every run; a scenario can override it,
  turn it off or add its own.
- **Observer group** — a small browser or device canary that measures the experience a
  real user gets while load groups generate the pressure.
- **Pacing** — how often a VUser starts a new iteration.
- **Ramp-up** — the period over which a group's VUsers are added.
- **Rendezvous** — a synchronization point that holds VUsers until enough arrive, then
  releases them together to create a true concurrency spike.
- **Replay** — a single-user, interactive execution of a script, with a debugger.
- **Shakeout** — a single-pass canary of each script group before the full load starts.
- **SLA gate** — a threshold that produces a run's pass/fail verdict.
- **Think time** — the pause a simulated human takes between actions.
- **Transaction** — a named, timed unit of work. Reporting is per transaction.
- **VUser** — one simulated concurrent client.

## Tips For Getting Good Results

- Set your **scope** (domain, project, release) before you start looking for anything.
- **Validate and replay** a script for one user before running it for thousands.
- Give every action a **meaningful name** — action names identify steps in diagnostics and become transaction labels when \`auto_transactions\` is \`"per_action"\`, and you cannot rename them after the fact in an archived report.
- Add at least one **assertion** per action. HTTP 4xx/5xx already fail by default; assertions also verify the expected business response.
- Use **think time and pacing** deliberately. A script with neither is a load generator
  pointed at your own infrastructure, not a model of user behavior.
- Import existing tests through the **review** flow rather than trusting a raw
  conversion — confirm warnings and secret bindings.
- Use a **shakeout** on important runs so a broken script fails one canary user, not
  the whole fleet.
- **Pin a baseline** per release and lean on load comparison and release trend to catch
  regressions early.
- Prefer **data pools and secrets** over hard-coded values so your load looks like real,
  varied traffic — and so no credential ends up in a report.
- Watch **throughput, latency percentiles, and error rate together**. Any one of them
  alone will mislead you.
`;export{e as default};